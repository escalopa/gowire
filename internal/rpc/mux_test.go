package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestMuxRoutesByMethod(t *testing.T) {
	t.Parallel()

	m := NewMux()
	m.Register("a", HandlerFunc(func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		return "handled " + method, nil
	}))
	m.Register("b", HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		return "b", nil
	}))

	got, err := m.Handle(t.Context(), "a", nil)
	if err != nil || got != "handled a" {
		t.Errorf(`Handle("a") = %v, %v; want "handled a", nil`, got, err)
	}

	_, err = m.Handle(t.Context(), "missing", nil)
	var rpcErr *Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != CodeMethodNotFound {
		t.Errorf(`Handle("missing") error = %v, want code %d`, err, CodeMethodNotFound)
	}
}

func TestMuxRegisterTwicePanics(t *testing.T) {
	t.Parallel()

	m := NewMux()
	h := HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	m.Register("x", h)

	defer func() {
		if recover() == nil {
			t.Error("registering the same method twice did not panic")
		}
	}()
	m.Register("x", h)
}

func TestMethodDecodesParams(t *testing.T) {
	t.Parallel()

	type params struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	var got params
	var calls int
	h := Method(func(_ context.Context, p params) (string, error) {
		calls++
		got = p
		return "ok", nil
	})

	tests := []struct {
		name     string
		raw      string
		want     params
		wantCode int
	}{
		{name: "all fields", raw: `{"name":"x","count":2}`, want: params{Name: "x", Count: 2}},
		{name: "unknown fields are ignored", raw: `{"name":"y","newField":[1]}`, want: params{Name: "y"}},
		{name: "absent params", raw: ``, want: params{}},
		{name: "null params", raw: `null`, want: params{}},
		{name: "wrong field type", raw: `{"count":"two"}`, wantCode: CodeInvalidParams},
		{name: "params is an array", raw: `[1,2]`, wantCode: CodeInvalidParams},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { // not parallel: shares got/calls
			got, calls = params{}, 0

			res, err := h.Handle(t.Context(), "m", json.RawMessage(tt.raw))

			if tt.wantCode != 0 {
				var rpcErr *Error
				if !errors.As(err, &rpcErr) || rpcErr.Code != tt.wantCode {
					t.Fatalf("error = %v, want code %d", err, tt.wantCode)
				}
				if calls != 0 {
					t.Error("handler was called despite invalid params")
				}
				return
			}
			if err != nil || res != "ok" {
				t.Fatalf("Handle() = %v, %v; want ok, nil", res, err)
			}
			if got != tt.want {
				t.Errorf("decoded params = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestErrorString(t *testing.T) {
	t.Parallel()

	err := Errorf(CodeInvalidParams, "bad %s", "thing")
	if got, want := err.Error(), "rpc error -32602: bad thing"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}
