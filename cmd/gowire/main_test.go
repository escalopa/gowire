package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/escalopa/gowire/internal/protocol"
	"github.com/escalopa/gowire/internal/protocol/protocoltest"
	"github.com/escalopa/gowire/internal/rpc"
)

// When this env var is set, the test binary behaves like the real gowire
// binary. TestSubprocess uses it to run main() in a child process.
const runMainEnv = "GOWIRE_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// sessionRequests is a full session exactly as tsc 7.1.2 sends it.
var sessionRequests = []struct{ id, method, params string }{
	{"api1", protocol.MethodInitialize, `{"positionEncodings":["utf-8","utf-16"]}`},
	{"api2", protocol.MethodOpenProject, `{"configFileName":"/app/tsconfig.json","projectHandle":"gowire@0.0.1:0","compilerOptions":{"module":199}}`},
	{"api3", protocol.MethodTransform, `{"fileName":"/app/a.go","content":"package a\n","projectHandle":"gowire@0.0.1:0"}`},
	{"api4", protocol.MethodCloseProject, `{"projectHandle":"gowire@0.0.1:0"}`},
}

// runSession plays sessionRequests the way TypeScript does: it sends one
// request, waits for its response, then sends the next. (TypeScript awaits
// initialize and openProject before anything that depends on them; gowire
// handles requests concurrently, so it relies on that.) Every result is
// checked against the protocol schema. Finally stdin is closed, which is
// how TypeScript stops a mapper.
func runSession(t *testing.T, stdin io.WriteCloser, stdout io.Reader) {
	t.Helper()
	w := rpc.NewWriter(stdin)
	r := rpc.NewReader(stdout)

	for _, req := range sessionRequests {
		msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"method":%q,"params":%s}`, req.id, req.method, req.params)
		if err := w.Write([]byte(msg)); err != nil {
			t.Fatalf("sending %s: %v", req.method, err)
		}

		body, err := r.Read()
		if err != nil {
			t.Fatalf("reading %s response: %v", req.method, err)
		}
		var resp struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *rpc.Error      `json:"error"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatalf("%s response %s: %v", req.method, body, err)
		}
		if resp.ID != req.id {
			t.Fatalf("response id = %q, want %q", resp.ID, req.id)
		}
		if resp.Error != nil {
			t.Fatalf("%s failed: %v", req.method, resp.Error)
		}
		protocoltest.ValidateResult(t, req.method, resp.Result)
	}

	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(); !errors.Is(err, io.EOF) {
		t.Errorf("want stdout to end after the last response, got %v", err)
	}
}

func TestRunFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		env        map[string]string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "version", args: []string{"-version"}, wantCode: 0, wantStdout: "(devel)"},
		{name: "unknown flag", args: []string{"-nope"}, wantCode: 2, wantStderr: "flag provided but not defined"},
		{name: "positional arguments", args: []string{"serve"}, wantCode: 2, wantStderr: "unexpected arguments"},
		{name: "help", args: []string{"-h"}, wantCode: 2, wantStderr: "TypeScript content mapper"},
		{name: "bad log level", env: map[string]string{"GOWIRE_LOG_LEVEL": "loud"}, wantCode: 2, wantStderr: "invalid GOWIRE_LOG_LEVEL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			getenv := func(k string) string { return tt.env[k] }

			code := run(t.Context(), tt.args, strings.NewReader(""), &stdout, &stderr, getenv)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d; stderr:\n%s", code, tt.wantCode, stderr.String())
			}
			if !strings.Contains(stdout.String(), tt.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), tt.wantStdout)
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestRunServesSession(t *testing.T) {
	t.Parallel()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var stderr syncBuffer
	getenv := func(k string) string {
		if k == "GOWIRE_LOG_LEVEL" {
			return "debug"
		}
		return ""
	}
	exit := make(chan int, 1)
	go func() {
		exit <- run(t.Context(), nil, inR, outW, &stderr, getenv)
		_ = outW.Close()
	}()

	runSession(t, inW, outR)

	if code := <-exit; code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr:\n%s", code, stderr.String())
	}
	for _, want := range []string{"starting", "initialized", "opened project", "closed project", "stdin closed"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("logs do not mention %q:\n%s", want, stderr.String())
		}
	}
}

func TestRunMalformedInputExitsWithError(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), nil, strings.NewReader("garbage\r\n\r\n"), &stdout, &stderr, func(string) string { return "" })
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "invalid header") {
		t.Errorf("stderr = %q, want it to explain the framing error", stderr.String())
	}
}

// TestSubprocess runs gowire as a real child process over OS pipes, which is
// exactly how TypeScript runs it.
func TestSubprocess(t *testing.T) {
	t.Parallel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe)
	cmd.Env = append(os.Environ(), runMainEnv+"=1", "GOWIRE_LOG_LEVEL=debug")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	runSession(t, stdin, stdout)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("gowire exited with %v; stderr:\n%s", err, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("gowire did not exit after stdin was closed")
	}
	if !strings.Contains(stderr.String(), "stdin closed") {
		t.Errorf("stderr does not show a clean shutdown:\n%s", stderr.String())
	}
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
