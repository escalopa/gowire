package rpc

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// DefaultMaxMessageSize is the largest message body a Reader accepts unless
// configured otherwise. Transform requests carry a whole source file, so this
// is generous, but it stops a corrupt header from triggering a huge allocation.
const DefaultMaxMessageSize = 64 << 20 // 64 MiB

// maxHeaderLineSize bounds a single header line, for the same reason.
const maxHeaderLineSize = 4 << 10 // 4 KiB

// Framing errors. Once one of these is returned the stream position is
// unknown, so the connection cannot be used any further.
var (
	ErrInvalidHeader        = errors.New("rpc: invalid header")
	ErrMissingContentLength = errors.New("rpc: missing Content-Length header")
	ErrInvalidContentLength = errors.New("rpc: invalid Content-Length")
	ErrMessageTooLarge      = errors.New("rpc: message too large")
)

// Reader reads Content-Length framed messages, the base protocol used by
// LSP and by TypeScript content mappers:
//
//	Content-Length: <n>\r\n
//	\r\n
//	<n bytes of JSON>
//
// Header names are case-insensitive and headers other than Content-Length
// (e.g. Content-Type) are ignored. Lines ending in a bare "\n" are accepted.
type Reader struct {
	r       *bufio.Reader
	maxSize int64
}

// NewReader returns a Reader that accepts bodies up to DefaultMaxMessageSize.
func NewReader(r io.Reader) *Reader {
	return NewReaderSize(r, DefaultMaxMessageSize)
}

// NewReaderSize returns a Reader that rejects bodies larger than maxSize bytes.
func NewReaderSize(r io.Reader, maxSize int64) *Reader {
	return &Reader{r: bufio.NewReader(r), maxSize: maxSize}
}

// Read returns the body of the next message. It returns io.EOF only when the
// stream ends cleanly between messages; a stream that ends inside a message
// yields io.ErrUnexpectedEOF.
func (r *Reader) Read() ([]byte, error) {
	contentLength := int64(-1)

	for first := true; ; first = false {
		line, err := r.readLine()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if first && len(line) == 0 {
					return nil, io.EOF
				}
				return nil, fmt.Errorf("rpc: reading header: %w", io.ErrUnexpectedEOF)
			}
			return nil, err
		}
		if len(line) == 0 {
			break // blank line ends the header block
		}

		name, value, ok := bytes.Cut(line, []byte(":"))
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrInvalidHeader, line)
		}
		if !bytes.EqualFold(bytes.TrimSpace(name), []byte("Content-Length")) {
			continue
		}

		n, err := strconv.ParseInt(string(bytes.TrimSpace(value)), 10, 64)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("%w: %q", ErrInvalidContentLength, value)
		}
		if contentLength >= 0 && contentLength != n {
			return nil, fmt.Errorf("%w: conflicting values %d and %d", ErrInvalidContentLength, contentLength, n)
		}
		contentLength = n
	}

	if contentLength < 0 {
		return nil, ErrMissingContentLength
	}
	if contentLength > r.maxSize {
		return nil, fmt.Errorf("%w: %d bytes (limit %d)", ErrMessageTooLarge, contentLength, r.maxSize)
	}

	body := make([]byte, contentLength)
	if _, err := io.ReadFull(r.r, body); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, fmt.Errorf("rpc: reading body: %w", err)
	}
	return body, nil
}

// readLine returns the next line without its "\r\n" or "\n" terminator.
// On EOF it returns whatever partial line was read along with io.EOF.
func (r *Reader) readLine() ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxHeaderLineSize {
			return nil, fmt.Errorf("%w: header line longer than %d bytes", ErrInvalidHeader, maxHeaderLineSize)
		}
		switch {
		case err == nil:
			line = bytes.TrimSuffix(line[:len(line)-1], []byte("\r"))
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		default:
			return line, err
		}
	}
}

// Writer writes Content-Length framed messages. It is safe for concurrent
// use: each message is written with a single Write call while holding a lock,
// so messages from different goroutines never interleave.
type Writer struct {
	mu sync.Mutex
	w  io.Writer
}

// NewWriter returns a Writer that writes framed messages to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w}
}

// Write frames body and writes it.
func (w *Writer) Write(body []byte) error {
	header := "Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n"
	msg := make([]byte, 0, len(header)+len(body))
	msg = append(msg, header...)
	msg = append(msg, body...)

	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.w.Write(msg)
	return err
}
