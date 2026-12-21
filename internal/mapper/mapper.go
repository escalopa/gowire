// Package mapper implements the four content mapper methods on top of
// internal/rpc: it negotiates the session, keeps per-project state, and hands
// each transform to a Transformer.
//
// Requests are handled concurrently (see rpc.Server), so ordering between
// dependent requests is the client's job. TypeScript provides it: it awaits
// initialize before anything else, and openProject before transforming files
// of that project.
package mapper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/escalopa/gowire/internal/protocol"
	"github.com/escalopa/gowire/internal/rpc"
)

// DiagnosticSource prefixes gowire's diagnostic codes in TypeScript's output.
const DiagnosticSource = "gowire"

// Codes for errors gowire reports inside TypeScript (optionDiagnostics now,
// transform diagnostics later). They are part of gowire's public surface:
// never renumber them.
const (
	CodeOptionsNotObject = 1001
	CodeUnknownOption    = 1002
)

// Error codes for protocol misuse, returned as JSON-RPC errors.
const (
	// CodeNotInitialized matches LSP's ServerNotInitialized.
	CodeNotInitialized = -32002
)

// Project is what gowire knows about one TypeScript project.
type Project struct {
	Handle          string
	ConfigFileName  string          // absolute tsconfig path, or ""
	CompilerOptions json.RawMessage // resolved compiler options, as sent by TypeScript
	Encoding        protocol.PositionEncoding
}

// Transformer turns one file into virtual TypeScript. It must be safe for
// concurrent use: TypeScript transforms several files at once.
type Transformer interface {
	Transform(ctx context.Context, p *Project, fileName, content string) (*protocol.TransformResult, error)
}

// Mapper holds the state of one mapper process: the negotiated encoding and
// the open projects, keyed by handle.
type Mapper struct {
	transformer Transformer
	logger      *slog.Logger

	mu       sync.Mutex
	encoding protocol.PositionEncoding // "" until initialize succeeds
	projects map[string]*Project
}

// New returns a Mapper that delegates transforms to t. A nil logger discards logs.
func New(t Transformer, logger *slog.Logger) *Mapper {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Mapper{transformer: t, logger: logger, projects: make(map[string]*Project)}
}

// Mux returns a router with the four protocol methods registered.
func (m *Mapper) Mux() *rpc.Mux {
	mux := rpc.NewMux()
	mux.Register(protocol.MethodInitialize, rpc.Method(m.initialize))
	mux.Register(protocol.MethodOpenProject, rpc.Method(m.openProject))
	mux.Register(protocol.MethodTransform, rpc.Method(m.transform))
	mux.Register(protocol.MethodCloseProject, rpc.Method(m.closeProject))
	return mux
}

// preferredEncodings lists what gowire can work in, best first. Go positions
// are byte offsets, so UTF-8 needs no conversion.
var preferredEncodings = []protocol.PositionEncoding{protocol.UTF8, protocol.UTF16}

func (m *Mapper) initialize(_ context.Context, p protocol.InitializeParams) (*protocol.InitializeResult, error) {
	if p.ProtocolVersion != 0 && p.ProtocolVersion != protocol.Version {
		return nil, rpc.Errorf(rpc.CodeInvalidRequest,
			"gowire supports content mapper protocol version %d, but TypeScript requested %d; upgrade gowire",
			protocol.Version, p.ProtocolVersion)
	}

	encoding, ok := chooseEncoding(p.PositionEncodings)
	if !ok {
		return nil, rpc.Errorf(rpc.CodeInvalidParams,
			"no supported position encoding in %v (gowire supports %v)", p.PositionEncodings, preferredEncodings)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.encoding != "" {
		return nil, rpc.Errorf(rpc.CodeInvalidRequest, "initialize called twice")
	}
	m.encoding = encoding
	m.logger.Info("initialized", "positionEncoding", encoding, "locale", p.Locale)

	return &protocol.InitializeResult{
		ProtocolVersion:  protocol.Version,
		PositionEncoding: encoding,
		DiagnosticSource: DiagnosticSource,
	}, nil
}

func chooseEncoding(offered []protocol.PositionEncoding) (protocol.PositionEncoding, bool) {
	for _, e := range preferredEncodings {
		if slices.Contains(offered, e) {
			return e, true
		}
	}
	return "", false
}

func (m *Mapper) openProject(_ context.Context, p protocol.OpenProjectParams) (*protocol.OpenProjectResult, error) {
	if p.ProjectHandle == "" {
		return nil, rpc.Errorf(rpc.CodeInvalidParams, "openProject: projectHandle is empty")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.encoding == "" {
		return nil, errNotInitialized(protocol.MethodOpenProject)
	}
	if _, exists := m.projects[p.ProjectHandle]; exists {
		// TypeScript closes before reopening; replacing keeps us working if that ever changes.
		m.logger.Warn("project opened twice; replacing it", "handle", p.ProjectHandle)
	}
	m.projects[p.ProjectHandle] = &Project{
		Handle:          p.ProjectHandle,
		ConfigFileName:  p.ConfigFileName,
		CompilerOptions: p.CompilerOptions,
		Encoding:        m.encoding,
	}
	m.logger.Info("opened project", "handle", p.ProjectHandle, "config", p.ConfigFileName)

	return &protocol.OpenProjectResult{OptionDiagnostics: checkOptions(p.Options)}, nil
}

// checkOptions validates the "options" object from the project's
// contentMappers entry. gowire has no options yet, so any key is reported:
// that catches typos instead of silently ignoring them.
func checkOptions(raw json.RawMessage) []protocol.OptionDiagnostic {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	var options map[string]json.RawMessage
	if err := json.Unmarshal(raw, &options); err != nil {
		return []protocol.OptionDiagnostic{{
			Path:        []any{},
			MessageText: "gowire options must be an object",
			Code:        CodeOptionsNotObject,
		}}
	}

	keys := make([]string, 0, len(options))
	for k := range options {
		keys = append(keys, k)
	}
	slices.Sort(keys) // deterministic output

	var diags []protocol.OptionDiagnostic
	for _, k := range keys {
		diags = append(diags, protocol.OptionDiagnostic{
			Path:        []any{k},
			MessageText: fmt.Sprintf("Unknown gowire option %q.", k),
			Code:        CodeUnknownOption,
		})
	}
	return diags
}

func (m *Mapper) transform(ctx context.Context, p protocol.TransformParams) (*protocol.TransformResult, error) {
	project, err := m.project(protocol.MethodTransform, p.ProjectHandle)
	if err != nil {
		return nil, err
	}
	result, err := m.transformer.Transform(ctx, project, p.FileName, p.Content)
	if err != nil {
		return nil, fmt.Errorf("transforming %s: %w", p.FileName, err)
	}
	return result, nil
}

func (m *Mapper) project(method, handle string) (*Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.encoding == "" {
		return nil, errNotInitialized(method)
	}
	project, ok := m.projects[handle]
	if !ok {
		return nil, rpc.Errorf(rpc.CodeInvalidParams, "%s: unknown project handle %q", method, handle)
	}
	return project, nil
}

// closeProject is idempotent: closing an unknown project is not an error,
// since there is nothing left to release.
func (m *Mapper) closeProject(_ context.Context, p protocol.CloseProjectParams) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.encoding == "" {
		return nil, errNotInitialized(protocol.MethodCloseProject)
	}
	delete(m.projects, p.ProjectHandle)
	m.logger.Info("closed project", "handle", p.ProjectHandle)
	return nil, nil
}

func errNotInitialized(method string) *rpc.Error {
	return rpc.Errorf(CodeNotInitialized, "%s called before initialize", method)
}
