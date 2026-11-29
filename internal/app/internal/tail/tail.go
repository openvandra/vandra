// Package tail keeps the end of what a child process writes, which is where
// it says why it stopped.
package tail

import (
	"bytes"
	"sync"
	"unicode/utf8"
)

// Buffer keeps the last bytes written to it, up to its size.
type Buffer struct {
	size int
	mu   sync.Mutex
	buf  []byte
}

func New(size int) *Buffer { return &Buffer{size: size} }

func (t *Buffer) Write(b []byte) (int, error) {
	n := len(b)
	if n > t.size {
		b = b[n-t.size:]
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if over := len(t.buf) + len(b) - t.size; over > 0 {
		t.buf = t.buf[:copy(t.buf, t.buf[over:])]
	}
	t.buf = append(t.buf, b...)
	return n, nil
}

// Last returns at most n bytes from the end, trimmed, starting on a whole
// UTF-8 sequence.
func (t *Buffer) Last(n int) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := bytes.TrimSpace(t.buf)
	if len(b) > n {
		b = b[len(b)-n:]
		for len(b) > 0 && !utf8.RuneStart(b[0]) {
			b = b[1:]
		}
	}
	return string(b)
}

// LastLine returns the last non-empty line.
func (t *Buffer) LastLine() string {
	s := t.Last(t.size)
	return s[bytes.LastIndexByte([]byte(s), '\n')+1:]
}
