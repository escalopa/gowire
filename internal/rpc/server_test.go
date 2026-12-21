package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testTimeout bounds every wait so a deadlock fails the test instead of hanging CI.
const testTimeout = 10 * time.Second

// response is a decoded server response plus its raw body.
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *Error          `json:"error"`
	raw     string
}

// client drives a Server over in-memory pipes, like TypeScript drives the
// mapper over stdin/stdout.
type client struct {
	t         *testing.T
	stdin     *io.PipeWriter
	writer    *Writer
	responses chan response
	served    chan error
}

func startServer(t *testing.T, s *Server) *client {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	c := &client{
		t:         t,
		stdin:     inW,
		writer:    NewWriter(inW),
		responses: make(chan response, 100),
		served:    make(chan error, 1),
	}

	go func() {
		err := s.Serve(t.Context(), inR, outW)
		_ = outW.Close()
		c.served <- err
	}()

	go func() {
		defer close(c.responses)
		r := NewReader(outR)
		for {
			body, err := r.Read()
			if err != nil {
				return
			}
			var resp response
			if err := json.Unmarshal(body, &resp); err != nil {
				t.Errorf("server sent invalid JSON %q: %v", body, err)
				return
			}
			resp.raw = string(body)
			c.responses <- resp
		}
	}()

	t.Cleanup(func() { _ = inW.Close() })
	return c
}

// send may be called from any goroutine, so it reports failures with Errorf.
func (c *client) send(body string) {
	c.t.Helper()
	if err := c.writer.Write([]byte(body)); err != nil {
		c.t.Errorf("sending %s: %v", body, err)
	}
}

func (c *client) recv() response {
	c.t.Helper()
	select {
	case resp, ok := <-c.responses:
		if !ok {
			c.t.Fatal("server closed its output before responding")
		}
		return resp
	case <-time.After(testTimeout):
		c.t.Fatal("timed out waiting for a response")
	}
	return response{}
}

// close ends the input stream (what TypeScript does to stop a mapper) and
// returns Serve's result.
func (c *client) close() error {
	c.t.Helper()
	_ = c.stdin.Close()
	select {
	case err := <-c.served:
		return err
	case <-time.After(testTimeout):
		c.t.Fatal("Serve did not return after stdin was closed")
	}
	return nil
}

// echoMux answers "echo" with its params and "ping" with "pong".
func echoMux() *Mux {
	m := NewMux()
	m.Register("echo", Method(func(_ context.Context, p json.RawMessage) (json.RawMessage, error) {
		return p, nil
	}))
	m.Register("ping", Method(func(context.Context, struct{}) (string, error) {
		return "pong", nil
	}))
	return m
}

func TestServeRequests(t *testing.T) {
	t.Parallel()

	m := echoMux()
	m.Register("nil", Method(func(context.Context, struct{}) (any, error) { return nil, nil }))
	m.Register("typed", Method(func(_ context.Context, p struct {
		Name string `json:"name"`
	}) (string, error) {
		return "hello " + p.Name, nil
	}))
	m.Register("rpcError", HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		return nil, Errorf(4242, "custom failure")
	}))
	m.Register("wrappedRPCError", HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		return nil, fmt.Errorf("context: %w", Errorf(4243, "wrapped failure"))
	}))
	m.Register("plainError", HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		return nil, errors.New("something broke")
	}))
	m.Register("panic", HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		panic("boom")
	}))
	m.Register("unmarshalable", HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		return make(chan int), nil
	}))

	tests := []struct {
		name        string
		request     string
		wantID      string
		wantResult  string
		wantErrCode int
		wantErrText string
	}{
		{
			name:       "string id (what TypeScript sends)",
			request:    `{"jsonrpc":"2.0","id":"api1","method":"echo","params":{"x":[1,2]}}`,
			wantID:     `"api1"`,
			wantResult: `{"x":[1,2]}`,
		},
		{
			name:       "number id is echoed verbatim",
			request:    `{"jsonrpc":"2.0","id":7,"method":"ping"}`,
			wantID:     `7`,
			wantResult: `"pong"`,
		},
		{
			name:       "large and fractional number ids",
			request:    `{"jsonrpc":"2.0","id":12345678901234567890.5,"method":"ping"}`,
			wantID:     `12345678901234567890.5`,
			wantResult: `"pong"`,
		},
		{
			name:       "nil result is sent as null",
			request:    `{"jsonrpc":"2.0","id":"n","method":"nil"}`,
			wantID:     `"n"`,
			wantResult: `null`,
		},
		{
			name:       "typed params, unknown fields ignored",
			request:    `{"jsonrpc":"2.0","id":1,"method":"typed","params":{"name":"gopher","future":true}}`,
			wantID:     `1`,
			wantResult: `"hello gopher"`,
		},
		{
			name:        "unknown method",
			request:     `{"jsonrpc":"2.0","id":2,"method":"nope"}`,
			wantID:      `2`,
			wantErrCode: CodeMethodNotFound,
			wantErrText: "nope",
		},
		{
			name:        "params of the wrong type",
			request:     `{"jsonrpc":"2.0","id":3,"method":"typed","params":{"name":42}}`,
			wantID:      `3`,
			wantErrCode: CodeInvalidParams,
			wantErrText: "typed",
		},
		{
			name:        "handler returns *Error",
			request:     `{"jsonrpc":"2.0","id":4,"method":"rpcError"}`,
			wantID:      `4`,
			wantErrCode: 4242,
			wantErrText: "custom failure",
		},
		{
			name:        "handler returns wrapped *Error",
			request:     `{"jsonrpc":"2.0","id":5,"method":"wrappedRPCError"}`,
			wantID:      `5`,
			wantErrCode: 4243,
			wantErrText: "wrapped failure",
		},
		{
			name:        "handler returns plain error",
			request:     `{"jsonrpc":"2.0","id":6,"method":"plainError"}`,
			wantID:      `6`,
			wantErrCode: CodeInternalError,
			wantErrText: "something broke",
		},
		{
			name:        "handler panics",
			request:     `{"jsonrpc":"2.0","id":7,"method":"panic"}`,
			wantID:      `7`,
			wantErrCode: CodeInternalError,
			wantErrText: "boom",
		},
		{
			name:        "result cannot be marshaled",
			request:     `{"jsonrpc":"2.0","id":8,"method":"unmarshalable"}`,
			wantID:      `8`,
			wantErrCode: CodeInternalError,
			wantErrText: "unmarshalable",
		},
		{
			name:        "body is not JSON",
			request:     `{"jsonrpc":`,
			wantID:      `null`,
			wantErrCode: CodeParseError,
		},
		{
			name:        "batch requests are rejected",
			request:     `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`,
			wantID:      `null`,
			wantErrCode: CodeInvalidRequest,
		},
		{
			name:        "missing method and id",
			request:     `{"jsonrpc":"2.0"}`,
			wantID:      `null`,
			wantErrCode: CodeInvalidRequest,
		},
		{
			name:        "wrong jsonrpc version",
			request:     `{"jsonrpc":"1.0","id":"v","method":"ping"}`,
			wantID:      `"v"`,
			wantErrCode: CodeInvalidRequest,
		},
		{
			name:        "missing jsonrpc version",
			request:     `{"id":"v","method":"ping"}`,
			wantID:      `"v"`,
			wantErrCode: CodeInvalidRequest,
		},
		{
			name:        "object id",
			request:     `{"jsonrpc":"2.0","id":{"x":1},"method":"ping"}`,
			wantID:      `null`,
			wantErrCode: CodeInvalidRequest,
		},
		{
			name:        "boolean id",
			request:     `{"jsonrpc":"2.0","id":true,"method":"ping"}`,
			wantID:      `null`,
			wantErrCode: CodeInvalidRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := startServer(t, &Server{Handler: m})

			c.send(tt.request)
			resp := c.recv()

			if resp.JSONRPC != Version {
				t.Errorf("jsonrpc = %q, want %q", resp.JSONRPC, Version)
			}
			if string(resp.ID) != tt.wantID {
				t.Errorf("id = %s, want %s", resp.ID, tt.wantID)
			}

			if tt.wantErrCode == 0 {
				if resp.Error != nil {
					t.Fatalf("unexpected error %+v", resp.Error)
				}
				if !strings.Contains(resp.raw, `"result":`) {
					t.Errorf("response %s has no result member", resp.raw)
				}
				if got := compactJSON(t, resp.Result); got != tt.wantResult {
					t.Errorf("result = %s, want %s", got, tt.wantResult)
				}
			} else {
				if resp.Error == nil {
					t.Fatalf("want error code %d, got result %s", tt.wantErrCode, resp.Result)
				}
				if strings.Contains(resp.raw, `"result":`) {
					t.Errorf("error response %s must not have a result member", resp.raw)
				}
				if resp.Error.Code != tt.wantErrCode {
					t.Errorf("error code = %d, want %d (%s)", resp.Error.Code, tt.wantErrCode, resp.Error.Message)
				}
				if !strings.Contains(resp.Error.Message, tt.wantErrText) {
					t.Errorf("error message = %q, want it to contain %q", resp.Error.Message, tt.wantErrText)
				}
			}

			// The server must survive every case above and keep answering.
			c.send(`{"jsonrpc":"2.0","id":"after","method":"ping"}`)
			if next := c.recv(); string(next.ID) != `"after"` || next.Error != nil {
				t.Errorf("follow-up request got %s, want a pong for id \"after\"", next.raw)
			}

			if err := c.close(); err != nil {
				t.Errorf("Serve() = %v, want nil after clean EOF", err)
			}
		})
	}
}

// Messages that need no answer must produce no output at all.
func TestServeDropsNotificationsAndResponses(t *testing.T) {
	t.Parallel()

	var called atomic.Bool
	m := echoMux()
	m.Register("notify", HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		called.Store(true)
		return nil, nil
	}))
	c := startServer(t, &Server{Handler: m})

	c.send(`{"jsonrpc":"2.0","method":"notify"}`)                // notification
	c.send(`{"jsonrpc":"2.0","id":null,"method":"notify"}`)      // null id is a notification too
	c.send(`{"jsonrpc":"2.0","id":"api9","result":{"ok":true}}`) // a response, though we never send requests
	c.send(`{"jsonrpc":"2.0","id":"api10","error":{"code":1,"message":"x"}}`)
	c.send(`{"jsonrpc":"2.0","id":"marker","method":"ping"}`)

	if resp := c.recv(); string(resp.ID) != `"marker"` {
		t.Fatalf("first response = %s, want the marker ping (something else was answered)", resp.raw)
	}
	if called.Load() {
		t.Error("handler was called for a notification")
	}
	if err := c.close(); err != nil {
		t.Errorf("Serve() = %v, want nil", err)
	}
}

// TypeScript keeps several transforms in flight, so the server must handle
// requests in parallel rather than one after another.
func TestServeHandlesRequestsConcurrently(t *testing.T) {
	t.Parallel()

	const n = 4
	var arrived sync.WaitGroup
	arrived.Add(n)
	allArrived := make(chan struct{})
	go func() { arrived.Wait(); close(allArrived) }()

	m := NewMux()
	m.Register("wait", Method(func(_ context.Context, i int) (int, error) {
		arrived.Done()
		select {
		case <-allArrived: // only reachable if all n handlers run at the same time
			return i, nil
		case <-time.After(testTimeout):
			return 0, errors.New("handlers were not run concurrently")
		}
	}))
	c := startServer(t, &Server{Handler: m, MaxConcurrency: n})

	for i := range n {
		c.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"wait","params":%d}`, i, i))
	}
	got := make(map[string]bool)
	for range n {
		resp := c.recv()
		if resp.Error != nil {
			t.Fatalf("request %s failed: %s", resp.ID, resp.Error.Message)
		}
		if string(resp.ID) != compactJSON(t, resp.Result) {
			t.Errorf("response for id %s carries result %s", resp.ID, resp.Result)
		}
		got[string(resp.ID)] = true
	}
	if len(got) != n {
		t.Errorf("got responses for %d distinct ids, want %d", len(got), n)
	}
	if err := c.close(); err != nil {
		t.Errorf("Serve() = %v, want nil", err)
	}
}

func TestServeRespectsMaxConcurrency(t *testing.T) {
	t.Parallel()

	const limit, requests = 2, 20
	var inFlight, peak atomic.Int32

	m := NewMux()
	m.Register("work", Method(func(context.Context, struct{}) (bool, error) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(time.Millisecond)
		return true, nil
	}))
	c := startServer(t, &Server{Handler: m, MaxConcurrency: limit})

	go func() {
		for i := range requests {
			c.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"work"}`, i))
		}
	}()
	for range requests {
		if resp := c.recv(); resp.Error != nil {
			t.Fatalf("request %s failed: %s", resp.ID, resp.Error.Message)
		}
	}
	if p := peak.Load(); p > limit {
		t.Errorf("peak concurrency = %d, want at most %d", p, limit)
	}
	if err := c.close(); err != nil {
		t.Errorf("Serve() = %v, want nil", err)
	}
}

// When TypeScript closes stdin, requests already being handled must still
// get their responses before Serve returns.
func TestServeWaitsForInFlightRequestsOnEOF(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})
	m := NewMux()
	m.Register("slow", Method(func(context.Context, struct{}) (string, error) {
		close(started)
		<-release
		return "done", nil
	}))
	c := startServer(t, &Server{Handler: m})

	c.send(`{"jsonrpc":"2.0","id":"s","method":"slow"}`)
	<-started
	_ = c.stdin.Close()

	select {
	case err := <-c.served:
		t.Fatalf("Serve returned %v while a request was still running", err)
	case <-time.After(20 * time.Millisecond):
	}

	close(release)
	if resp := c.recv(); compactJSON(t, resp.Result) != `"done"` {
		t.Errorf("response = %s, want result \"done\"", resp.raw)
	}
	if err := c.close(); err != nil {
		t.Errorf("Serve() = %v, want nil", err)
	}
}

func TestServeStreamErrors(t *testing.T) {
	t.Parallel()

	t.Run("malformed framing stops the server", func(t *testing.T) {
		t.Parallel()
		s := &Server{Handler: echoMux()}
		err := s.Serve(t.Context(), strings.NewReader("Content-Length two\r\n\r\n"), io.Discard)
		if !errors.Is(err, ErrInvalidHeader) {
			t.Errorf("Serve() = %v, want %v", err, ErrInvalidHeader)
		}
	})

	t.Run("truncated message", func(t *testing.T) {
		t.Parallel()
		s := &Server{Handler: echoMux()}
		err := s.Serve(t.Context(), strings.NewReader("Content-Length: 50\r\n\r\n{}"), io.Discard)
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("Serve() = %v, want %v", err, io.ErrUnexpectedEOF)
		}
	})

	t.Run("message over the size limit", func(t *testing.T) {
		t.Parallel()
		s := &Server{Handler: echoMux(), MaxMessageSize: 10}
		input := frame(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		err := s.Serve(t.Context(), strings.NewReader(input), io.Discard)
		if !errors.Is(err, ErrMessageTooLarge) {
			t.Errorf("Serve() = %v, want %v", err, ErrMessageTooLarge)
		}
	})

	t.Run("write failure stops the server and cancels handlers", func(t *testing.T) {
		t.Parallel()
		errBroken := errors.New("broken pipe")
		var sawCancel atomic.Bool

		m := echoMux()
		m.Register("watch", Method(func(ctx context.Context, _ struct{}) (bool, error) {
			select {
			case <-ctx.Done():
				sawCancel.Store(true)
			case <-time.After(testTimeout):
			}
			return true, nil
		}))
		// "watch" runs while "ping" fails to write; that failure must cancel watch's context.
		input := frame(`{"jsonrpc":"2.0","id":1,"method":"watch"}`) + frame(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
		s := &Server{Handler: m, MaxConcurrency: 2}

		err := s.Serve(t.Context(), strings.NewReader(input), failingWriter{err: errBroken})
		if !errors.Is(err, errBroken) {
			t.Errorf("Serve() = %v, want %v", err, errBroken)
		}
		if !sawCancel.Load() {
			t.Error("handler context was not canceled after the write failure")
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		s := &Server{Handler: echoMux()}
		err := s.Serve(ctx, strings.NewReader(frame(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)), io.Discard)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Serve() = %v, want %v", err, context.Canceled)
		}
	})

	t.Run("nil handler", func(t *testing.T) {
		t.Parallel()
		if err := (&Server{}).Serve(t.Context(), strings.NewReader(""), io.Discard); err == nil {
			t.Error("Serve() with nil Handler succeeded, want an error")
		}
	})
}

func TestServeLogsPanicsAndDroppedMessages(t *testing.T) {
	t.Parallel()

	var logs syncBuffer
	m := echoMux()
	m.Register("panic", HandlerFunc(func(context.Context, string, json.RawMessage) (any, error) {
		panic("kaboom")
	}))
	s := &Server{
		Handler: m,
		Logger:  slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	input := frame(`{"jsonrpc":"2.0","id":1,"method":"panic"}`) +
		frame(`{"jsonrpc":"2.0","method":"someNotification"}`) +
		frame(`{"jsonrpc":"2.0","id":"api3","result":null}`)

	if err := s.Serve(t.Context(), strings.NewReader(input), io.Discard); err != nil {
		t.Fatalf("Serve() = %v", err)
	}
	for _, want := range []string{"handler panicked", "kaboom", "stack=", "someNotification", "unexpected response", "api3"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs do not mention %q:\n%s", want, logs.String())
		}
	}
}

func compactJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return buf.String()
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
