// Package protocoltest checks messages against TypeScript's official content
// mapper schema, vendored in schema/contentmapper.schema.json.
package protocoltest

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed schema/contentmapper.schema.json
var schemaJSON []byte

// schemaURL is only an identifier for the in-memory copy; nothing is fetched.
const schemaURL = "https://gowire.invalid/contentmapper.schema.json"

var compiler = sync.OnceValues(func() (*jsonschema.Compiler, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	if err != nil {
		return nil, fmt.Errorf("parsing vendored schema: %w", err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(schemaURL, doc); err != nil {
		return nil, fmt.Errorf("loading vendored schema: %w", err)
	}
	return c, nil
})

var (
	schemasMu sync.Mutex
	schemas   = map[string]*jsonschema.Schema{}
)

// schemaAt compiles (and caches) the sub-schema at a JSON pointer in the
// vendored schema, e.g. "/x-methods/initialize/result".
func schemaAt(pointer string) (*jsonschema.Schema, error) {
	schemasMu.Lock()
	defer schemasMu.Unlock()
	if s, ok := schemas[pointer]; ok {
		return s, nil
	}
	c, err := compiler()
	if err != nil {
		return nil, err
	}
	s, err := c.Compile(schemaURL + "#" + pointer)
	if err != nil {
		return nil, fmt.Errorf("compiling schema at %s: %w", pointer, err)
	}
	schemas[pointer] = s
	return s, nil
}

// Methods returns the method names the schema defines, sorted.
func Methods() ([]string, error) {
	var doc struct {
		Methods map[string]json.RawMessage `json:"x-methods"`
	}
	if err := json.Unmarshal(schemaJSON, &doc); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(doc.Methods))
	for name := range doc.Methods {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// ValidateResult reports a test error if result is not a valid response
// result for method.
func ValidateResult(t testing.TB, method string, result json.RawMessage) {
	t.Helper()
	validate(t, "/x-methods/"+method+"/result", result)
}

// ValidateParams reports a test error if params are not valid request
// params for method. Useful to keep hand-written test requests realistic.
func ValidateParams(t testing.TB, method string, params json.RawMessage) {
	t.Helper()
	validate(t, "/x-methods/"+method+"/params", params)
}

// Validate reports a test error if value does not match the schema at the
// given JSON pointer, e.g. "/definitions/SpanMapSegment".
func Validate(t testing.TB, pointer string, value json.RawMessage) {
	t.Helper()
	validate(t, pointer, value)
}

func validate(t testing.TB, pointer string, value json.RawMessage) {
	t.Helper()
	if err := Check(pointer, value); err != nil {
		t.Error(err)
	}
}

// Check returns an error if value does not match the schema at pointer.
func Check(pointer string, value json.RawMessage) error {
	s, err := schemaAt(pointer)
	if err != nil {
		return err
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(value))
	if err != nil {
		return fmt.Errorf("value for %s is not valid JSON: %w", pointer, err)
	}
	if err := s.Validate(inst); err != nil {
		return fmt.Errorf("%s does not match the protocol schema at %s:\n%w", value, pointer, err)
	}
	return nil
}
