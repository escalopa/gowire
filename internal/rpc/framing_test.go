package rpc

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
)

func frame(body string) string {
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
}

func TestReaderRead(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr error
	}{
		{
			name:  "single message",
			input: frame(`{"a":1}`),
			want:  []string{`{"a":1}`},
		},
		{
			name:  "several messages back to back",
			input: frame(`{"a":1}`) + frame(`{"b":2}`) + frame(`[]`),
			want:  []string{`{"a":1}`, `{"b":2}`, `[]`},
		},
		{
			name:  "extra headers are ignored",
			input: "Content-Type: application/vscode-jsonrpc; charset=utf-8\r\nContent-Length: 2\r\n\r\n{}",
			want:  []string{`{}`},
		},
		{
			name:  "header name is case-insensitive",
			input: "content-length: 2\r\n\r\n{}",
			want:  []string{`{}`},
		},
		{
			name:  "whitespace around value",
			input: "Content-Length:    2  \r\n\r\n{}",
			want:  []string{`{}`},
		},
		{
			name:  "bare LF line endings",
			input: "Content-Length: 2\n\n{}",
			want:  []string{`{}`},
		},
		{
			name:  "zero-length body",
			input: "Content-Length: 0\r\n\r\n",
			want:  []string{``},
		},
		{
			name:  "body containing CRLF and multibyte characters",
			input: frame("{\"s\":\"a\r\n\r\nb ü 🚀\"}"),
			want:  []string{"{\"s\":\"a\r\n\r\nb ü 🚀\"}"},
		},
		{
			name:  "repeated identical Content-Length",
			input: "Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}",
			want:  []string{`{}`},
		},
		{
			name:    "empty stream",
			input:   "",
			wantErr: io.EOF,
		},
		{
			name:    "missing Content-Length",
			input:   "Content-Type: x\r\n\r\n{}",
			wantErr: ErrMissingContentLength,
		},
		{
			name:    "blank line only",
			input:   "\r\n",
			wantErr: ErrMissingContentLength,
		},
		{
			name:    "header without colon",
			input:   "Content-Length 2\r\n\r\n{}",
			wantErr: ErrInvalidHeader,
		},
		{
			name:    "non-numeric length",
			input:   "Content-Length: two\r\n\r\n{}",
			wantErr: ErrInvalidContentLength,
		},
		{
			name:    "negative length",
			input:   "Content-Length: -1\r\n\r\n",
			wantErr: ErrInvalidContentLength,
		},
		{
			name:    "conflicting lengths",
			input:   "Content-Length: 2\r\nContent-Length: 3\r\n\r\n{}",
			wantErr: ErrInvalidContentLength,
		},
		{
			name:    "header line too long",
			input:   "X-Junk: " + strings.Repeat("a", maxHeaderLineSize) + "\r\nContent-Length: 2\r\n\r\n{}",
			wantErr: ErrInvalidHeader,
		},
		{
			name:    "stream ends inside header",
			input:   "Content-Length: 2\r\n",
			wantErr: io.ErrUnexpectedEOF,
		},
		{
			name:    "stream ends inside header line",
			input:   "Content-Len",
			wantErr: io.ErrUnexpectedEOF,
		},
		{
			name:    "stream ends inside body",
			input:   "Content-Length: 10\r\n\r\n{}",
			wantErr: io.ErrUnexpectedEOF,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := NewReader(strings.NewReader(tt.input))

			var got []string
			for range tt.want {
				body, err := r.Read()
				if err != nil {
					t.Fatalf("Read() error = %v, want message %d of %d", err, len(got)+1, len(tt.want))
				}
				got = append(got, string(body))
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("message %d = %q, want %q", i, got[i], tt.want[i])
				}
			}

			wantErr := tt.wantErr
			if wantErr == nil {
				wantErr = io.EOF // everything consumed: next read is a clean EOF
			}
			if _, err := r.Read(); !errors.Is(err, wantErr) {
				t.Errorf("final Read() error = %v, want %v", err, wantErr)
			}
		})
	}
}

func TestReaderMaxSize(t *testing.T) {
	t.Parallel()

	r := NewReaderSize(strings.NewReader(frame("12345")+frame("123456")), 5)

	if body, err := r.Read(); err != nil || string(body) != "12345" {
		t.Fatalf("Read() = %q, %v; want body at the limit to be accepted", body, err)
	}
	if _, err := r.Read(); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("Read() error = %v, want %v", err, ErrMessageTooLarge)
	}
}

func TestWriterWrite(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	w := NewWriter(&buf)
	for _, body := range []string{`{"a":1}`, ``, "ü🚀"} {
		if err := w.Write([]byte(body)); err != nil {
			t.Fatalf("Write(%q) error = %v", body, err)
		}
	}

	// Exactly the bytes TypeScript's own writer produces.
	want := "Content-Length: 7\r\n\r\n{\"a\":1}" + "Content-Length: 0\r\n\r\n" + "Content-Length: 6\r\n\r\nü🚀"
	if buf.String() != want {
		t.Errorf("written = %q, want %q", buf.String(), want)
	}
}

func TestWriterReportsErrors(t *testing.T) {
	t.Parallel()

	errBroken := errors.New("broken pipe")
	w := NewWriter(failingWriter{err: errBroken})
	if err := w.Write([]byte(`{}`)); !errors.Is(err, errBroken) {
		t.Fatalf("Write() error = %v, want %v", err, errBroken)
	}
}

// TestWriterConcurrent checks that concurrent writes never interleave:
// every message must come back intact through a Reader.
func TestWriterConcurrent(t *testing.T) {
	t.Parallel()

	const goroutines, perGoroutine = 16, 50
	var buf bytes.Buffer
	w := NewWriter(&buf)

	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			for i := range perGoroutine {
				body := fmt.Sprintf(`{"g":%d,"i":%d,"pad":%q}`, g, i, strings.Repeat("x", g*i))
				if err := w.Write([]byte(body)); err != nil {
					t.Errorf("Write() error = %v", err)
				}
			}
		})
	}
	wg.Wait()

	seen := make(map[string]bool)
	r := NewReader(&buf)
	for {
		body, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Read() error = %v (messages interleaved?)", err)
		}
		seen[string(body)] = true
	}
	if len(seen) != goroutines*perGoroutine {
		t.Fatalf("read %d distinct messages, want %d", len(seen), goroutines*perGoroutine)
	}
}

// FuzzReader feeds arbitrary bytes to the Reader. It must never panic, and
// every body it returns must be exactly as long as the header claimed.
func FuzzReader(f *testing.F) {
	f.Add([]byte(frame(`{"jsonrpc":"2.0","id":"api1","method":"initialize"}`)))
	f.Add([]byte("Content-Length: 3\r\n\r\nabcContent-Length: 0\r\n\r\n"))
	f.Add([]byte("content-length: 99999999999999999999\r\n\r\n"))
	f.Add([]byte("Content-Length: 2\nX: y\n\n{}"))
	f.Add([]byte(":\r\n\r\n"))

	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReaderSize(bytes.NewReader(data), 1<<16)
		for range 100 {
			body, err := r.Read()
			if err != nil {
				return
			}
			if len(body) > 1<<16 {
				t.Fatalf("body of %d bytes exceeds the limit", len(body))
			}
		}
	})
}

// FuzzRoundTrip checks that whatever the Writer frames, the Reader returns unchanged.
func FuzzRoundTrip(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0"}`), []byte(""))
	f.Add([]byte("Content-Length: 5\r\n\r\n"), []byte("\r\n\r\n"))

	f.Fuzz(func(t *testing.T, a, b []byte) {
		var buf bytes.Buffer
		w := NewWriter(&buf)
		if err := w.Write(a); err != nil {
			t.Fatal(err)
		}
		if err := w.Write(b); err != nil {
			t.Fatal(err)
		}

		r := NewReader(&buf)
		for _, want := range [][]byte{a, b} {
			got, err := r.Read()
			if err != nil {
				t.Fatalf("Read() error = %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("Read() = %q, want %q", got, want)
			}
		}
		if _, err := r.Read(); !errors.Is(err, io.EOF) {
			t.Fatalf("final Read() error = %v, want io.EOF", err)
		}
	})
}

type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }
