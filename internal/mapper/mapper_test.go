package mapper_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/escalopa/gowire/internal/mapper"
	"github.com/escalopa/gowire/internal/protocol"
	"github.com/escalopa/gowire/internal/protocol/protocoltest"
	"github.com/escalopa/gowire/internal/rpc"
)

// Requests as tsc 7.1.2 sends them.
const (
	initTS71    = `{"positionEncodings":["utf-8","utf-16"]}`
	openProject = `{"configFileName":"/app/tsconfig.json","projectHandle":"gowire@0.0.1:0","compilerOptions":{"module":199,"strict":true}}`
	transformA  = `{"fileName":"/app/a.go","content":"package a\n","projectHandle":"gowire@0.0.1:0"}`
	closeA      = `{"projectHandle":"gowire@0.0.1:0"}`
)

// session wraps a Mapper's router and checks every request and successful
// result against the protocol schema.
type session struct {
	t   *testing.T
	mux *rpc.Mux
}

func newSession(t *testing.T, tr mapper.Transformer) *session {
	t.Helper()
	if tr == nil {
		tr = mapper.Placeholder{}
	}
	return &session{t: t, mux: mapper.New(tr, nil).Mux()}
}

// call sends a request and returns the marshaled result, or the RPC error.
func (s *session) call(method, params string) (json.RawMessage, *rpc.Error) {
	s.t.Helper()
	result, err := s.mux.Handle(s.t.Context(), method, json.RawMessage(params))
	if err != nil {
		var rpcErr *rpc.Error
		if !errors.As(err, &rpcErr) {
			rpcErr = &rpc.Error{Code: rpc.CodeInternalError, Message: err.Error()}
		}
		return nil, rpcErr
	}
	raw, mErr := json.Marshal(result)
	if mErr != nil {
		s.t.Fatalf("%s result does not marshal: %v", method, mErr)
	}
	protocoltest.ValidateResult(s.t, method, raw)
	return raw, nil
}

// mustCall fails the test if the request returns an error.
func (s *session) mustCall(method, params string) string {
	s.t.Helper()
	raw, err := s.call(method, params)
	if err != nil {
		s.t.Fatalf("%s(%s) failed: %v", method, params, err)
	}
	return string(raw)
}

func (s *session) wantError(method, params string, code int, text string) {
	s.t.Helper()
	raw, err := s.call(method, params)
	if err == nil {
		s.t.Fatalf("%s(%s) = %s, want error code %d", method, params, raw, code)
	}
	if err.Code != code {
		s.t.Errorf("%s error code = %d, want %d (%s)", method, err.Code, code, err.Message)
	}
	if !strings.Contains(err.Message, text) {
		s.t.Errorf("%s error = %q, want it to mention %q", method, err.Message, text)
	}
}

func TestInitialize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		params   string
		want     string
		wantCode int
		wantText string
	}{
		{
			name:   "TypeScript 7.1 offers both, gowire picks utf-8",
			params: initTS71,
			want:   `{"protocolVersion":1,"positionEncoding":"utf-8","diagnosticSource":"gowire"}`,
		},
		{
			name:   "utf-16 only",
			params: `{"positionEncodings":["utf-16"]}`,
			want:   `{"protocolVersion":1,"positionEncoding":"utf-16","diagnosticSource":"gowire"}`,
		},
		{
			name:   "future host sends protocolVersion 1",
			params: `{"protocolVersion":1,"locale":"en-US","positionEncodings":["utf-16","utf-8"]}`,
			want:   `{"protocolVersion":1,"positionEncoding":"utf-8","diagnosticSource":"gowire"}`,
		},
		{
			name:     "unsupported protocol version",
			params:   `{"protocolVersion":2,"positionEncodings":["utf-8"]}`,
			wantCode: rpc.CodeInvalidRequest,
			wantText: "upgrade gowire",
		},
		{
			name:     "no common encoding",
			params:   `{"positionEncodings":["utf-32"]}`,
			wantCode: rpc.CodeInvalidParams,
			wantText: "position encoding",
		},
		{
			name:     "no encodings at all",
			params:   `{}`,
			wantCode: rpc.CodeInvalidParams,
			wantText: "position encoding",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newSession(t, nil)
			if tt.wantCode != 0 {
				s.wantError(protocol.MethodInitialize, tt.params, tt.wantCode, tt.wantText)
				// A failed initialize leaves the mapper uninitialized, so it can be retried.
				s.mustCall(protocol.MethodInitialize, initTS71)
				return
			}
			if got := s.mustCall(protocol.MethodInitialize, tt.params); got != tt.want {
				t.Errorf("result = %s, want %s", got, tt.want)
			}
		})
	}

	t.Run("twice", func(t *testing.T) {
		t.Parallel()
		s := newSession(t, nil)
		s.mustCall(protocol.MethodInitialize, initTS71)
		s.wantError(protocol.MethodInitialize, initTS71, rpc.CodeInvalidRequest, "twice")
	})
}

func TestMethodsRequireInitialize(t *testing.T) {
	t.Parallel()

	for method, params := range map[string]string{
		protocol.MethodOpenProject:  openProject,
		protocol.MethodTransform:    transformA,
		protocol.MethodCloseProject: closeA,
	} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			newSession(t, nil).wantError(method, params, mapper.CodeNotInitialized, "before initialize")
		})
	}
}

func TestOpenProjectOptions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		options string // the "options" member, or "" to leave it out
		want    string
	}{
		{name: "no options", options: "", want: `{}`},
		{name: "null options", options: `null`, want: `{}`},
		{name: "empty object", options: `{}`, want: `{}`},
		{
			name:    "unknown options are reported, sorted",
			options: `{"zeta":true,"alpha":1}`,
			want: `{"optionDiagnostics":[` +
				`{"path":["alpha"],"messageText":"Unknown gowire option \"alpha\".","code":1002},` +
				`{"path":["zeta"],"messageText":"Unknown gowire option \"zeta\".","code":1002}]}`,
		},
		{
			name:    "options must be an object",
			options: `[1,2]`,
			want:    `{"optionDiagnostics":[{"path":[],"messageText":"gowire options must be an object","code":1001}]}`,
		},
		{
			name:    "a string is not an object either",
			options: `"strict"`,
			want:    `{"optionDiagnostics":[{"path":[],"messageText":"gowire options must be an object","code":1001}]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			params := `{"configFileName":"/app/tsconfig.json","projectHandle":"h","compilerOptions":{}`
			if tt.options != "" {
				params += `,"options":` + tt.options
			}
			params += `}`
			protocoltest.ValidateParams(t, protocol.MethodOpenProject, json.RawMessage(params))

			s := newSession(t, nil)
			s.mustCall(protocol.MethodInitialize, initTS71)
			if got := s.mustCall(protocol.MethodOpenProject, params); got != tt.want {
				t.Errorf("result =\n  %s\nwant\n  %s", got, tt.want)
			}
		})
	}
}

func TestOpenProjectRequiresHandle(t *testing.T) {
	t.Parallel()
	s := newSession(t, nil)
	s.mustCall(protocol.MethodInitialize, initTS71)
	s.wantError(protocol.MethodOpenProject, `{"configFileName":"","projectHandle":"","compilerOptions":{}}`, rpc.CodeInvalidParams, "projectHandle")
}

func TestTransformUsesPlaceholder(t *testing.T) {
	t.Parallel()
	s := newSession(t, nil)
	s.mustCall(protocol.MethodInitialize, initTS71)
	s.mustCall(protocol.MethodOpenProject, openProject)

	got := s.mustCall(protocol.MethodTransform, transformA)
	want, _ := json.Marshal(struct {
		Text      string `json:"text"`
		Extension string `json:"extension"`
	}{mapper.PlaceholderText, ".ts"})
	if got != string(want) {
		t.Errorf("transform = %s, want %s", got, want)
	}
}

// recorder is a Transformer that records what it was given.
type recorder struct {
	mu    sync.Mutex
	calls []recordedCall
	err   error
}

type recordedCall struct {
	project           mapper.Project
	fileName, content string
}

func (r *recorder) Transform(_ context.Context, p *mapper.Project, fileName, content string) (*protocol.TransformResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, recordedCall{project: *p, fileName: fileName, content: content})
	if r.err != nil {
		return nil, r.err
	}
	return &protocol.TransformResult{MappedOutput: protocol.MappedOutput{
		Text:      fmt.Sprintf("// %s in %s\nexport {};\n", fileName, p.Handle),
		Extension: protocol.ExtensionTS,
	}}, nil
}

func TestTransformPassesProjectToTransformer(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	s := newSession(t, rec)
	s.mustCall(protocol.MethodInitialize, `{"positionEncodings":["utf-16"]}`)
	s.mustCall(protocol.MethodOpenProject, openProject)
	s.mustCall(protocol.MethodTransform, transformA)

	if len(rec.calls) != 1 {
		t.Fatalf("transformer called %d times, want 1", len(rec.calls))
	}
	c := rec.calls[0]
	if c.fileName != "/app/a.go" || c.content != "package a\n" {
		t.Errorf("transformer got file %q with content %q", c.fileName, c.content)
	}
	p := c.project
	if p.Handle != "gowire@0.0.1:0" || p.ConfigFileName != "/app/tsconfig.json" || p.Encoding != protocol.UTF16 {
		t.Errorf("transformer got project %+v", p)
	}
	if string(p.CompilerOptions) != `{"module":199,"strict":true}` {
		t.Errorf("compiler options = %s", p.CompilerOptions)
	}
}

func TestTransformErrors(t *testing.T) {
	t.Parallel()

	t.Run("unknown project", func(t *testing.T) {
		t.Parallel()
		s := newSession(t, nil)
		s.mustCall(protocol.MethodInitialize, initTS71)
		s.wantError(protocol.MethodTransform, transformA, rpc.CodeInvalidParams, "unknown project handle")
	})

	t.Run("transformer failure names the file", func(t *testing.T) {
		t.Parallel()
		s := newSession(t, &recorder{err: errors.New("cannot load package")})
		s.mustCall(protocol.MethodInitialize, initTS71)
		s.mustCall(protocol.MethodOpenProject, openProject)
		s.wantError(protocol.MethodTransform, transformA, rpc.CodeInternalError, "/app/a.go: cannot load package")
	})
}

func TestProjectLifecycle(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	s := newSession(t, rec)
	s.mustCall(protocol.MethodInitialize, initTS71)

	open := func(handle, config string) {
		s.mustCall(protocol.MethodOpenProject,
			fmt.Sprintf(`{"configFileName":%q,"projectHandle":%q,"compilerOptions":{}}`, config, handle))
	}
	transform := func(handle string) (json.RawMessage, *rpc.Error) {
		return s.call(protocol.MethodTransform,
			fmt.Sprintf(`{"fileName":"/x.go","content":"package x","projectHandle":%q}`, handle))
	}

	open("p1", "/one/tsconfig.json")
	open("p2", "/two/tsconfig.json")

	// Projects are isolated: each transform sees its own project.
	for _, h := range []string{"p1", "p2"} {
		if _, err := transform(h); err != nil {
			t.Fatalf("transform in %s: %v", h, err)
		}
	}
	if rec.calls[0].project.ConfigFileName != "/one/tsconfig.json" || rec.calls[1].project.ConfigFileName != "/two/tsconfig.json" {
		t.Errorf("projects were mixed up: %+v", rec.calls)
	}

	// Reopening a handle replaces it.
	open("p1", "/one-moved/tsconfig.json")
	if _, err := transform("p1"); err != nil {
		t.Fatal(err)
	}
	if got := rec.calls[2].project.ConfigFileName; got != "/one-moved/tsconfig.json" {
		t.Errorf("reopened project config = %q", got)
	}

	// Closing releases the project; closing again (or an unknown one) is fine.
	if got := s.mustCall(protocol.MethodCloseProject, `{"projectHandle":"p1"}`); got != "null" {
		t.Errorf("closeProject = %s, want null", got)
	}
	s.mustCall(protocol.MethodCloseProject, `{"projectHandle":"p1"}`)
	s.mustCall(protocol.MethodCloseProject, `{"projectHandle":"never-opened"}`)
	if _, err := transform("p1"); err == nil || err.Code != rpc.CodeInvalidParams {
		t.Errorf("transform after close: error = %v, want invalid params", err)
	}
	if _, err := transform("p2"); err != nil {
		t.Errorf("closing p1 affected p2: %v", err)
	}
}

// A full session through the real transport, with many transforms in flight
// while projects open and close, as TypeScript does. Run with -race.
func TestConcurrentSessionOverRPC(t *testing.T) {
	t.Parallel()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	served := make(chan error, 1)
	go func() {
		s := &rpc.Server{Handler: mapper.New(&recorder{}, nil).Mux(), MaxConcurrency: 8}
		served <- s.Serve(t.Context(), inR, outW)
		_ = outW.Close()
	}()

	type result struct {
		id   string
		body response
	}
	results := make(chan result, 1000)
	go func() {
		r := rpc.NewReader(outR)
		for {
			b, err := r.Read()
			if err != nil {
				close(results)
				return
			}
			var resp response
			if err := json.Unmarshal(b, &resp); err != nil {
				t.Errorf("bad response %s: %v", b, err)
			}
			var id string
			_ = json.Unmarshal(resp.ID, &id)
			results <- result{id: id, body: resp}
		}
	}()

	w := rpc.NewWriter(inW)
	send := func(id, method, params string) {
		msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"method":%q,"params":%s}`, id, method, params)
		if err := w.Write([]byte(msg)); err != nil {
			t.Errorf("send: %v", err)
		}
	}

	send("init", protocol.MethodInitialize, initTS71)
	if r := <-results; r.id != "init" || r.body.Error != nil {
		t.Fatalf("initialize: %+v", r)
	}

	const projects, filesPerProject = 4, 25
	for p := range projects {
		send(fmt.Sprintf("open%d", p), protocol.MethodOpenProject,
			fmt.Sprintf(`{"configFileName":"","projectHandle":"p%d","compilerOptions":{}}`, p))
	}
	for range projects {
		if r := <-results; r.body.Error != nil {
			t.Fatalf("openProject: %+v", r.body.Error)
		}
	}

	expected := 0
	for p := range projects {
		for f := range filesPerProject {
			send(fmt.Sprintf("t%d-%d", p, f), protocol.MethodTransform,
				fmt.Sprintf(`{"fileName":"/f%d.go","content":"package f","projectHandle":"p%d"}`, f, p))
			expected++
		}
	}
	for range expected {
		r := <-results
		if r.body.Error != nil {
			t.Errorf("transform %s failed: %s", r.id, r.body.Error.Message)
			continue
		}
		protocoltest.ValidateResult(t, protocol.MethodTransform, r.body.Result)
		var out protocol.TransformResult
		if err := json.Unmarshal(r.body.Result, &out); err != nil {
			t.Fatal(err)
		}
		var p, f int
		if _, err := fmt.Sscanf(r.id, "t%d-%d", &p, &f); err != nil {
			t.Fatalf("unexpected id %q", r.id)
		}
		if want := fmt.Sprintf("// /f%d.go in p%d\n", f, p); !strings.HasPrefix(out.Text, want) {
			t.Errorf("response %s has text %q, want prefix %q", r.id, out.Text, want)
		}
	}

	for p := range projects {
		send(fmt.Sprintf("close%d", p), protocol.MethodCloseProject, fmt.Sprintf(`{"projectHandle":"p%d"}`, p))
	}
	for range projects {
		if r := <-results; r.body.Error != nil || string(r.body.Result) != "null" {
			t.Errorf("closeProject: %+v", r.body)
		}
	}

	_ = inW.Close()
	if err := <-served; err != nil {
		t.Errorf("Serve() = %v, want nil", err)
	}
}

type response struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpc.Error      `json:"error"`
}
