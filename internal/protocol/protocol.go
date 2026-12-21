// Package protocol defines the messages of the TypeScript content mapper
// protocol, as published in TypeScript's schemas/contentmapper.schema.json
// and described in the handbook:
// https://www.typescriptlang.org/docs/handbook/content-mappers/implementation.html
//
// Field names and JSON shapes follow the schema exactly; tests validate
// every result type against a vendored copy of it (see testdata/).
// Diagnostic directives are not modeled because gowire does not emit them.
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Method names. TypeScript sends all requests; the mapper only responds.
const (
	MethodInitialize   = "initialize"
	MethodOpenProject  = "openProject"
	MethodTransform    = "transform"
	MethodCloseProject = "closeProject"
)

// Version is the protocol version gowire speaks. TypeScript 7.1 neither sends
// nor checks it, but TypeScript's main branch sends protocolVersion and
// rejects mappers that don't echo the same number, so gowire always includes it.
const Version = 1

// PositionEncoding is the coordinate space for offsets in mappings and
// diagnostics, negotiated during initialize.
type PositionEncoding string

// Position encodings. UTF-8 offsets are byte offsets, which is what Go's
// go/token positions already are.
const (
	UTF8  PositionEncoding = "utf-8"
	UTF16 PositionEncoding = "utf-16"
)

// InitializeParams is sent once, right after TypeScript starts the mapper.
type InitializeParams struct {
	// ProtocolVersion is zero when the host does not send one (TypeScript 7.1).
	ProtocolVersion   int                `json:"protocolVersion,omitempty"`
	Locale            string             `json:"locale,omitempty"`
	PositionEncodings []PositionEncoding `json:"positionEncodings"`
}

// InitializeResult answers initialize.
type InitializeResult struct {
	ProtocolVersion  int              `json:"protocolVersion"`
	PositionEncoding PositionEncoding `json:"positionEncoding"`
	// DiagnosticSource prefixes mapper-authored diagnostic codes
	// (it becomes the LSP Diagnostic.source).
	DiagnosticSource string `json:"diagnosticSource"`
}

// OpenProjectParams describes a TypeScript project using this mapper.
type OpenProjectParams struct {
	// ConfigFileName is the absolute tsconfig path, or "" for inferred projects.
	ConfigFileName string `json:"configFileName"`
	// ProjectHandle is an opaque, process-local id, e.g. "gowire@0.1.0:0".
	ProjectHandle string `json:"projectHandle"`
	// Options is the "options" value of the mapper's contentMappers entry.
	Options json.RawMessage `json:"options,omitempty"`
	// CompilerOptions are resolved, not raw: enums such as module are numbers.
	CompilerOptions json.RawMessage `json:"compilerOptions"`
}

// OpenProjectResult answers openProject. ConfigIdentity and WatchedFiles are
// only allowed for mappers that declare dynamicConfig, which gowire doesn't yet.
type OpenProjectResult struct {
	ConfigIdentity    string             `json:"configIdentity,omitempty"`
	WatchedFiles      []string           `json:"watchedFiles,omitempty"`
	OptionDiagnostics []OptionDiagnostic `json:"optionDiagnostics,omitempty"`
}

// OptionDiagnostic reports an invalid value in the mapper's options.
type OptionDiagnostic struct {
	// Path locates the value inside the options object: property names
	// (string) and array indices (int). An empty path means the object itself.
	Path        []any  `json:"path"`
	MessageText string `json:"messageText"`
	Code        int    `json:"code"`
}

// CloseProjectParams tells the mapper to release a project's state.
// The result is always null.
type CloseProjectParams struct {
	ProjectHandle string `json:"projectHandle"`
}

// TransformParams asks for the virtual TypeScript of one file.
type TransformParams struct {
	FileName      string `json:"fileName"` // absolute path
	Content       string `json:"content"`  // may differ from disk: unsaved editor buffer
	ProjectHandle string `json:"projectHandle"`
}

// Extension determines how TypeScript parses the virtual text.
type Extension string

// ExtensionTS is the only extension gowire produces: type declarations only.
const ExtensionTS Extension = ".ts"

// MappedOutput is virtual source text plus its mapping to the original file.
type MappedOutput struct {
	Text      string    `json:"text"`
	Extension Extension `json:"extension"`
	// Mappings link virtual spans to original spans. Empty means the whole
	// output is synthesized: diagnostics in it point at the top of the file.
	Mappings []Segment `json:"mappings,omitempty"`
}

// TransformResult answers transform.
type TransformResult struct {
	MappedOutput
	// Diagnostics are for unparseable input only: they block type checking
	// of the virtual file. Offsets are in original-source coordinates.
	Diagnostics  []Diagnostic   `json:"diagnostics,omitempty"`
	Supplemental []MappedOutput `json:"supplemental,omitempty"`
}

// Diagnostic is a mapper-authored error in original-source coordinates.
type Diagnostic struct {
	MessageText string `json:"messageText"`
	Start       int    `json:"start"`
	Length      int    `json:"length"`
	Code        int    `json:"code"`
}

// SpanKind describes how positions inside a segment correspond.
type SpanKind int

// Span kinds.
const (
	// Verbatim segments have identical text on both sides; positions map one-to-one.
	Verbatim SpanKind = 0
	// Atom segments map as a whole; interior positions clamp to the ends.
	Atom SpanKind = 1
	// Alias segments are atoms whose texts name the same entity; TypeScript
	// shows the original text in messages.
	Alias SpanKind = 2
)

// Feature is a bitmask of language-service features a segment takes part in.
type Feature uint32

// Language-service features.
const (
	FeatureHover Feature = 1 << iota
	FeatureSignatureHelp
	FeatureCompletion
	FeatureDefinition
	FeatureTypeDefinition
	FeatureImplementation
	FeatureReferences
	FeatureDocumentHighlights
	FeatureRename
	FeatureCallHierarchy
	FeatureCodeActions
	FeatureFormatting
	FeatureInlayHints
	FeatureSemanticTokens
	FeatureFoldingRanges
	FeatureSelectionRanges
	FeatureLinkedEditing
	FeatureAutoInsert
	FeatureDocumentSymbols
	FeatureCodeLens

	FeatureNone Feature = 0
	FeatureAll  Feature = 1<<20 - 1 // 1048575
)

// Segment maps one virtual span to one original span. On the wire it is a
// tuple: [virtualStart, virtualLength, originalStart, originalLength, kind, features?],
// where an omitted features element means FeatureAll.
//
// Note that the zero Features value is FeatureNone; use NewSegment to get
// the protocol's default of FeatureAll.
type Segment struct {
	VirtualStart, VirtualLength   int
	OriginalStart, OriginalLength int
	Kind                          SpanKind
	Features                      Feature
}

// NewSegment returns a segment that takes part in all language features.
func NewSegment(virtualStart, virtualLength, originalStart, originalLength int, kind SpanKind) Segment {
	return Segment{
		VirtualStart: virtualStart, VirtualLength: virtualLength,
		OriginalStart: originalStart, OriginalLength: originalLength,
		Kind: kind, Features: FeatureAll,
	}
}

// MarshalJSON encodes the segment as a tuple, omitting features when it is FeatureAll.
func (s Segment) MarshalJSON() ([]byte, error) {
	tuple := []int{s.VirtualStart, s.VirtualLength, s.OriginalStart, s.OriginalLength, int(s.Kind)}
	if s.Features != FeatureAll {
		tuple = append(tuple, int(s.Features))
	}
	return json.Marshal(tuple)
}

// UnmarshalJSON decodes a tuple. Extra trailing elements are ignored, since
// the protocol may add elements in later versions.
func (s *Segment) UnmarshalJSON(data []byte) error {
	var tuple []int
	if err := json.Unmarshal(data, &tuple); err != nil {
		return fmt.Errorf("span map segment: %w", err)
	}
	if len(tuple) < 5 {
		return errors.New("span map segment: want at least 5 elements")
	}
	*s = Segment{
		VirtualStart: tuple[0], VirtualLength: tuple[1],
		OriginalStart: tuple[2], OriginalLength: tuple[3],
		Kind: SpanKind(tuple[4]), Features: FeatureAll,
	}
	if len(tuple) > 5 {
		s.Features = Feature(tuple[5])
	}
	return nil
}
