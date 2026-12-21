package rpc

import (
	"encoding/json"
	"fmt"
)

// Version is the only JSON-RPC version this package speaks.
const Version = "2.0"

// Standard JSON-RPC 2.0 error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Error is a JSON-RPC error object. Handlers can return an *Error to control
// the code sent to the client; any other error becomes CodeInternalError.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Errorf returns an *Error with the given code and formatted message.
func Errorf(code int, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func (e *Error) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// incoming is any message read from the client. The ID is kept as raw JSON so
// it can be echoed back byte-for-byte, whether the client used a string
// (TypeScript sends "api1", "api2", …) or a number.
type incoming struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// hasID reports whether the message carries a non-null id, i.e. whether the
// client expects a response.
func (m *incoming) hasID() bool {
	return len(m.ID) > 0 && string(m.ID) != "null"
}

// validID reports whether the id is a string or a number, the only kinds
// JSON-RPC 2.0 allows.
func (m *incoming) validID() bool {
	switch m.ID[0] {
	case '"':
		var s string
		return json.Unmarshal(m.ID, &s) == nil
	default:
		var n json.Number
		return json.Unmarshal(m.ID, &n) == nil
	}
}

// nullID is used when a response must be sent but the request's id could
// not be determined (e.g. the body was not valid JSON).
var nullID = json.RawMessage("null")

// successResponse always includes "result", even when it is null: JSON-RPC
// requires exactly one of result or error to be present.
type successResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type errorResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *Error          `json:"error"`
}
