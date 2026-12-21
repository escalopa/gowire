// Package rpc implements the JSON-RPC 2.0 transport that TypeScript uses to
// talk to content mappers: Content-Length framed messages over stdio, with
// the client sending every request and the mapper only responding.
//
// It knows nothing about the content mapper methods themselves; those are
// registered on a Mux by the protocol layer.
//
// Wire format, as written by TypeScript (microsoft/typescript-go,
// internal/jsonrpc):
//
//	Content-Length: 52\r\n
//	\r\n
//	{"jsonrpc":"2.0","id":"api1","method":"initialize",…}
package rpc
