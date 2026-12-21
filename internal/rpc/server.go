package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"runtime/debug"
	"sync"
)

// Server answers JSON-RPC 2.0 requests read from a stream, typically stdin,
// and writes responses to another, typically stdout.
//
// It is built for the TypeScript content mapper protocol, where the client
// (tsc or the language server) sends every request and the mapper only ever
// responds:
//
//   - Requests are handled concurrently, because TypeScript may have several
//     transforms in flight. Responses can therefore be sent out of order;
//     the client matches them by id.
//   - Notifications and stray responses are logged and dropped.
//   - A panicking handler produces a CodeInternalError response instead of
//     crashing the process (TypeScript disables a mapper after five failures).
//   - Batch requests are not supported.
type Server struct {
	// Handler answers requests. Required.
	Handler Handler

	// MaxConcurrency limits how many requests are handled at once.
	// Zero means runtime.GOMAXPROCS(0).
	MaxConcurrency int

	// MaxMessageSize limits the size of a request body.
	// Zero means DefaultMaxMessageSize.
	MaxMessageSize int64

	// Logger receives diagnostics such as dropped messages and handler
	// panics. Nil discards them. Never point it at the response stream.
	Logger *slog.Logger
}

// Serve handles requests from r until r reaches EOF, then waits for in-flight
// requests to finish and returns nil. It returns an error if the stream is
// malformed (framing can't be recovered) or a response cannot be written.
//
// The context passed to handlers is canceled when ctx is canceled or when
// writing a response fails. Serve does not interrupt a blocked read of r;
// close r to stop it.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	if s.Handler == nil {
		return errors.New("rpc: Server.Handler is nil")
	}

	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	c := &conn{
		server: s,
		writer: NewWriter(w),
		logger: s.logger(),
		cancel: cancel,
	}
	reader := NewReaderSize(r, s.maxMessageSize())
	sem := make(chan struct{}, s.maxConcurrency())

	var readErr error
	for ctx.Err() == nil {
		body, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			readErr = err
			break
		}

		req, ok := c.parse(body)
		if !ok {
			continue
		}

		sem <- struct{}{} // backpressure: stop reading while all workers are busy
		c.wg.Go(func() {
			defer func() { <-sem }()
			c.respond(ctx, req)
		})
	}

	c.wg.Wait()
	if readErr == nil && c.writeErr() == nil {
		readErr = parent.Err() // stopped because the caller canceled
	}
	return errors.Join(readErr, c.writeErr())
}

func (s *Server) maxConcurrency() int {
	if s.MaxConcurrency > 0 {
		return s.MaxConcurrency
	}
	return runtime.GOMAXPROCS(0)
}

func (s *Server) maxMessageSize() int64 {
	if s.MaxMessageSize > 0 {
		return s.MaxMessageSize
	}
	return DefaultMaxMessageSize
}

func (s *Server) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.New(slog.DiscardHandler)
}

// conn holds the state of a single Serve call.
type conn struct {
	server *Server
	writer *Writer
	logger *slog.Logger
	cancel context.CancelFunc
	wg     sync.WaitGroup

	errMu sync.Mutex
	err   error
}

// parse validates a message body. It returns the request and true if it
// should be handled; otherwise it has already sent an error response (or
// decided to drop the message) and returns false.
func (c *conn) parse(body []byte) (*incoming, bool) {
	if !json.Valid(body) {
		c.sendError(nullID, Errorf(CodeParseError, "parse error: body is not valid JSON"))
		return nil, false
	}

	var msg incoming
	if err := json.Unmarshal(body, &msg); err != nil {
		// Valid JSON but not an object, e.g. a batch array.
		c.sendError(nullID, Errorf(CodeInvalidRequest, "invalid request: expected a JSON object"))
		return nil, false
	}

	switch {
	case msg.Method == "" && msg.hasID():
		c.logger.Warn("dropping unexpected response from client", "id", string(msg.ID))
		return nil, false
	case msg.Method == "":
		c.sendError(nullID, Errorf(CodeInvalidRequest, "invalid request: missing method"))
		return nil, false
	case !msg.hasID():
		c.logger.Debug("dropping notification", "method", msg.Method)
		return nil, false
	case !msg.validID():
		c.sendError(nullID, Errorf(CodeInvalidRequest, "invalid request: id must be a string or a number"))
		return nil, false
	case msg.JSONRPC != Version:
		c.sendError(msg.ID, Errorf(CodeInvalidRequest, "invalid request: jsonrpc must be %q", Version))
		return nil, false
	}
	return &msg, true
}

// respond runs the handler for req and writes its response.
func (c *conn) respond(ctx context.Context, req *incoming) {
	result, err := c.call(ctx, req)
	if err != nil {
		var rpcErr *Error
		if !errors.As(err, &rpcErr) {
			rpcErr = &Error{Code: CodeInternalError, Message: err.Error()}
		}
		c.sendError(req.ID, rpcErr)
		return
	}

	body, err := json.Marshal(successResponse{JSONRPC: Version, ID: req.ID, Result: result})
	if err != nil {
		c.logger.Error("cannot marshal result", "method", req.Method, "error", err)
		c.sendError(req.ID, Errorf(CodeInternalError, "cannot marshal result of %s: %v", req.Method, err))
		return
	}
	c.write(body)
}

// call runs the handler, turning a panic into an error.
func (c *conn) call(ctx context.Context, req *incoming) (result any, err error) {
	defer func() {
		if p := recover(); p != nil {
			c.logger.Error("handler panicked", "method", req.Method, "panic", p, "stack", string(debug.Stack()))
			result, err = nil, Errorf(CodeInternalError, "internal error in %s: panic: %v", req.Method, p)
		}
	}()
	return c.server.Handler.Handle(ctx, req.Method, req.Params)
}

func (c *conn) sendError(id json.RawMessage, rpcErr *Error) {
	body, err := json.Marshal(errorResponse{JSONRPC: Version, ID: id, Error: rpcErr})
	if err != nil {
		// Only Data can fail to marshal; drop it rather than the whole error.
		body, err = json.Marshal(errorResponse{JSONRPC: Version, ID: id, Error: &Error{Code: rpcErr.Code, Message: rpcErr.Message}})
		if err != nil {
			c.setErr(fmt.Errorf("rpc: marshaling error response: %w", err))
			return
		}
	}
	c.write(body)
}

func (c *conn) write(body []byte) {
	if err := c.writer.Write(body); err != nil {
		c.setErr(fmt.Errorf("rpc: writing response: %w", err))
	}
}

// setErr records the first write error and stops the server: if responses
// can't be delivered, there is no point reading more requests.
func (c *conn) setErr(err error) {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	if c.err == nil {
		c.err = err
		c.cancel()
	}
}

func (c *conn) writeErr() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.err
}
