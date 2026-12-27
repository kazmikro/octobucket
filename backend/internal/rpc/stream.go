package rpc

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// DefaultMaxLine is the largest accepted inbound message (bytes, without '\n').
const DefaultMaxLine = 8 << 20

// ErrLineTooLong is returned by LineReader when a line exceeds the limit.
// The oversized line has been fully consumed; the next call continues with
// the following line.
var ErrLineTooLong = errors.New("rpc: message exceeds maximum line length")

// LineReader reads '\n'-terminated lines with an upper size bound.
type LineReader struct {
	r     *bufio.Reader
	limit int
}

func NewLineReader(r io.Reader, limit int) *LineReader {
	if limit <= 0 {
		limit = DefaultMaxLine
	}
	return &LineReader{r: bufio.NewReaderSize(r, 64<<10), limit: limit}
}

// ReadLine returns the next line without the trailing "\n" or "\r\n".
// A final line without a terminator is returned before io.EOF.
func (l *LineReader) ReadLine() ([]byte, error) {
	var buf []byte
	var tooLong bool
	for {
		chunk, err := l.r.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > l.limit+2 { // +2 tolerates the "\r\n" terminator
				tooLong = true
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case err == nil:
			if tooLong {
				return nil, ErrLineTooLong
			}
			return trimEOL(buf), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if tooLong {
				return nil, ErrLineTooLong
			}
			if len(buf) > 0 {
				return trimEOL(buf), nil
			}
			return nil, io.EOF
		default:
			return nil, err
		}
	}
}

func trimEOL(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	if n := len(b); n > 0 && b[n-1] == '\r' {
		b = b[:n-1]
	}
	return b
}

// LineWriter serialises values as single JSON lines; safe for concurrent use.
type LineWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func NewLineWriter(w io.Writer) *LineWriter { return &LineWriter{w: w} }

func (lw *LineWriter) Write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	lw.mu.Lock()
	defer lw.mu.Unlock()
	_, err = lw.w.Write(b)
	return err
}
