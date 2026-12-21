package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
)

// Handler answers a single request. The returned value is marshaled as the
// response's result. Returning an *Error sends that error to the client;
// any other error is sent as CodeInternalError.
type Handler interface {
	Handle(ctx context.Context, method string, params json.RawMessage) (any, error)
}

// HandlerFunc adapts a function to the Handler interface.
type HandlerFunc func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Handle calls f.
func (f HandlerFunc) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	return f(ctx, method, params)
}

// Mux routes requests to a handler by method name. Unknown methods get
// CodeMethodNotFound. Routes must be registered before the Mux is served.
type Mux struct {
	routes map[string]Handler
}

// NewMux returns an empty Mux.
func NewMux() *Mux {
	return &Mux{routes: make(map[string]Handler)}
}

// Register adds a handler for method. It panics if the method is already
// registered, since that is always a programming error.
func (m *Mux) Register(method string, h Handler) {
	if _, dup := m.routes[method]; dup {
		panic(fmt.Sprintf("rpc: method %q registered twice", method))
	}
	m.routes[method] = h
}

// Handle dispatches to the handler registered for method.
func (m *Mux) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	h, ok := m.routes[method]
	if !ok {
		return nil, Errorf(CodeMethodNotFound, "method not found: %s", method)
	}
	return h.Handle(ctx, method, params)
}

// Method builds a Handler from a typed function. Params are decoded into P
// (unknown fields are ignored so newer clients keep working, as the content
// mapper protocol only evolves in backward-compatible ways); a decoding
// failure is reported as CodeInvalidParams without calling fn.
func Method[P, R any](fn func(ctx context.Context, params P) (R, error)) Handler {
	return HandlerFunc(func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		var params P
		if len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
			if err := json.Unmarshal(raw, &params); err != nil {
				return nil, Errorf(CodeInvalidParams, "invalid params for %s: %v", method, err)
			}
		}
		return fn(ctx, params)
	})
}
