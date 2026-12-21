package protocol_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/escalopa/gowire/internal/protocol"
	"github.com/escalopa/gowire/internal/protocol/protocoltest"
)

// The schema must define exactly the methods gowire implements. If a
// TypeScript update adds one, this fails and the schema bump PR must handle it.
func TestSchemaMethodsMatch(t *testing.T) {
	t.Parallel()

	got, err := protocoltest.Methods()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		protocol.MethodCloseProject,
		protocol.MethodInitialize,
		protocol.MethodOpenProject,
		protocol.MethodTransform,
	}
	if !slices.Equal(got, want) {
		t.Errorf("schema methods = %v, want %v", got, want)
	}
}

func TestResultsMatchSchema(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		method string
		value  any
		want   string // exact JSON gowire sends
	}{
		{
			name:   "initialize",
			method: protocol.MethodInitialize,
			value:  protocol.InitializeResult{ProtocolVersion: protocol.Version, PositionEncoding: protocol.UTF8, DiagnosticSource: "gowire"},
			want:   `{"protocolVersion":1,"positionEncoding":"utf-8","diagnosticSource":"gowire"}`,
		},
		{
			name:   "openProject, nothing to report",
			method: protocol.MethodOpenProject,
			value:  protocol.OpenProjectResult{},
			want:   `{}`,
		},
		{
			name:   "openProject with option diagnostics",
			method: protocol.MethodOpenProject,
			value: protocol.OpenProjectResult{OptionDiagnostics: []protocol.OptionDiagnostic{
				{Path: []any{"nilSlices", 0}, MessageText: "bad", Code: 1001},
				{Path: []any{}, MessageText: "options must be an object", Code: 1002},
			}},
			want: `{"optionDiagnostics":[{"path":["nilSlices",0],"messageText":"bad","code":1001},{"path":[],"messageText":"options must be an object","code":1002}]}`,
		},
		{
			name:   "transform, minimal",
			method: protocol.MethodTransform,
			value:  protocol.TransformResult{MappedOutput: protocol.MappedOutput{Text: "export {};\n", Extension: protocol.ExtensionTS}},
			want:   `{"text":"export {};\n","extension":".ts"}`,
		},
		{
			name:   "transform, everything",
			method: protocol.MethodTransform,
			value: protocol.TransformResult{
				MappedOutput: protocol.MappedOutput{
					Text:      "export type A = string;\n",
					Extension: protocol.ExtensionTS,
					Mappings: []protocol.Segment{
						protocol.NewSegment(12, 1, 5, 1, protocol.Verbatim),
						{VirtualStart: 16, VirtualLength: 6, OriginalStart: 7, OriginalLength: 6, Kind: protocol.Atom, Features: protocol.FeatureHover | protocol.FeatureDefinition},
					},
				},
				Diagnostics:  []protocol.Diagnostic{{MessageText: "syntax error", Start: 0, Length: 3, Code: 2001}},
				Supplemental: []protocol.MappedOutput{{Text: "export {};", Extension: protocol.ExtensionTS}},
			},
			want: `{"text":"export type A = string;\n","extension":".ts","mappings":[[12,1,5,1,0],[16,6,7,6,1,9]],` +
				`"diagnostics":[{"messageText":"syntax error","start":0,"length":3,"code":2001}],` +
				`"supplemental":[{"text":"export {};","extension":".ts"}]}`,
		},
		{
			name:   "closeProject",
			method: protocol.MethodCloseProject,
			value:  nil,
			want:   `null`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := json.Marshal(tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("JSON =\n  %s\nwant\n  %s", got, tt.want)
			}
			protocoltest.ValidateResult(t, tt.method, got)
		})
	}
}

// The validator itself must reject bad results, or the tests above prove nothing.
func TestSchemaRejectsInvalidResults(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, method, value string
	}{
		{"initialize without diagnosticSource", protocol.MethodInitialize, `{"positionEncoding":"utf-8"}`},
		{"initialize with blank diagnosticSource", protocol.MethodInitialize, `{"positionEncoding":"utf-8","diagnosticSource":"  "}`},
		{"initialize with unknown encoding", protocol.MethodInitialize, `{"positionEncoding":"utf-32","diagnosticSource":"x"}`},
		{"transform without extension", protocol.MethodTransform, `{"text":""}`},
		{"transform with .go extension", protocol.MethodTransform, `{"text":"","extension":".go"}`},
		{"transform with short segment", protocol.MethodTransform, `{"text":"","extension":".ts","mappings":[[0,1,0,1]]}`},
		{"transform with negative offset", protocol.MethodTransform, `{"text":"","extension":".ts","mappings":[[-1,1,0,1,0]]}`},
		{"transform with unknown kind", protocol.MethodTransform, `{"text":"","extension":".ts","mappings":[[0,1,0,1,7]]}`},
		{"closeProject with a value", protocol.MethodCloseProject, `{}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := protocoltest.Check("/x-methods/"+tt.method+"/result", json.RawMessage(tt.value)); err == nil {
				t.Errorf("schema accepted invalid %s result %s", tt.method, tt.value)
			}
		})
	}
}

// Requests exactly as tsc 7.1.2 sends them (captured with TS_CONTENT_MAPPER_DEBUG=1)
// must decode into our types and match the schema.
func TestDecodeRealRequests(t *testing.T) {
	t.Parallel()

	t.Run("initialize", func(t *testing.T) {
		t.Parallel()
		raw := `{"positionEncodings":["utf-8","utf-16"]}`
		protocoltest.ValidateParams(t, protocol.MethodInitialize, json.RawMessage(raw))
		var p protocol.InitializeParams
		mustDecode(t, raw, &p)
		if !slices.Equal(p.PositionEncodings, []protocol.PositionEncoding{protocol.UTF8, protocol.UTF16}) || p.ProtocolVersion != 0 {
			t.Errorf("decoded %+v", p)
		}
	})

	t.Run("openProject", func(t *testing.T) {
		t.Parallel()
		raw := `{"configFileName":"/tmp/app/tsconfig.json","projectHandle":"gowire@0.0.1:0","options":{"a":1},` +
			`"compilerOptions":{"module":199,"noEmit":true,"project":"/tmp/app","strict":true,"configFilePath":"/tmp/app/tsconfig.json","runExternalCode":true}}`
		protocoltest.ValidateParams(t, protocol.MethodOpenProject, json.RawMessage(raw))
		var p protocol.OpenProjectParams
		mustDecode(t, raw, &p)
		if p.ProjectHandle != "gowire@0.0.1:0" || string(p.Options) != `{"a":1}` || !strings.Contains(string(p.CompilerOptions), `"module":199`) {
			t.Errorf("decoded %+v", p)
		}
	})

	t.Run("transform", func(t *testing.T) {
		t.Parallel()
		raw := `{"fileName":"/tmp/app/a.go","content":"package a\n","projectHandle":"gowire@0.0.1:0"}`
		protocoltest.ValidateParams(t, protocol.MethodTransform, json.RawMessage(raw))
		var p protocol.TransformParams
		mustDecode(t, raw, &p)
		if p.FileName != "/tmp/app/a.go" || p.Content != "package a\n" {
			t.Errorf("decoded %+v", p)
		}
	})

	t.Run("closeProject", func(t *testing.T) {
		t.Parallel()
		raw := `{"projectHandle":"gowire@0.0.1:0"}`
		protocoltest.ValidateParams(t, protocol.MethodCloseProject, json.RawMessage(raw))
	})
}

func TestSegmentJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		seg  protocol.Segment
		json string
	}{
		{"all features are omitted", protocol.NewSegment(1, 2, 3, 4, protocol.Alias), `[1,2,3,4,2]`},
		{"no features", protocol.Segment{VirtualLength: 1, OriginalLength: 1, Kind: protocol.Atom}, `[0,1,0,1,1,0]`},
		{"some features", protocol.Segment{Kind: protocol.Verbatim, Features: protocol.FeatureRename | protocol.FeatureHover}, `[0,0,0,0,0,257]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := json.Marshal(tt.seg)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.json {
				t.Errorf("Marshal = %s, want %s", got, tt.json)
			}
			protocoltest.Validate(t, "/definitions/SpanMapSegment", got)

			var back protocol.Segment
			mustDecode(t, tt.json, &back)
			if back != tt.seg {
				t.Errorf("round trip = %+v, want %+v", back, tt.seg)
			}
		})
	}

	t.Run("extra trailing elements are ignored", func(t *testing.T) {
		t.Parallel()
		var s protocol.Segment
		mustDecode(t, `[1,2,3,4,0,8,99]`, &s)
		if s.Features != protocol.FeatureDefinition {
			t.Errorf("Features = %d, want %d", s.Features, protocol.FeatureDefinition)
		}
	})

	t.Run("invalid tuples", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{`[1,2,3,4]`, `{"a":1}`, `[1,2,3,4,"x"]`} {
			var s protocol.Segment
			if err := json.Unmarshal([]byte(raw), &s); err == nil {
				t.Errorf("Unmarshal(%s) succeeded, want an error", raw)
			}
		}
	})
}

func TestFeatureAllCoversEveryFlag(t *testing.T) {
	t.Parallel()
	if protocol.FeatureAll != 1048575 {
		t.Errorf("FeatureAll = %d, want 1048575 (from the protocol schema)", protocol.FeatureAll)
	}
	if protocol.FeatureCodeLens != 524288 {
		t.Errorf("FeatureCodeLens = %d, want 524288", protocol.FeatureCodeLens)
	}
}

func mustDecode(t *testing.T, raw string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), v); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
}
