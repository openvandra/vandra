package agentprocess

import (
	"errors"
	"io"
	"sync"
)

// maxBehind bounds the output a Node has read from its holder and not yet
// taken: all the holder keeps, and as much again come since.
const maxBehind = 2 * maxOutLog

var errBehind = errors.New("hold: the Node fell too far behind the agent's output")

// outBuffer passes output from the holder's connection on to the Node,
// reading it as it comes so that a Node busy for a while is not taken for
// one that went: the holder lets go of a Node that stops reading.
type outBuffer struct {
	mu     sync.Mutex
	more   *sync.Cond
	chunks [][]byte
	size   int
	err    error // the end of the output, once the writer is done
	gone   bool  // the reader let go
}

func newOutBuffer() *outBuffer {
	b := &outBuffer{}
	b.more = sync.NewCond(&b.mu)
	return b
}

// Write keeps p for Read; it fails once the reader let go or falls too
// far behind.
func (b *outBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.gone:
		return 0, io.ErrClosedPipe
	case b.size+len(p) > maxBehind:
		return 0, errBehind
	}
	b.chunks = append(b.chunks, append([]byte(nil), p...))
	b.size += len(p)
	b.more.Broadcast()
	return len(p), nil
}

// CloseWithError ends the output after what was written, with err.
func (b *outBuffer) CloseWithError(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err == nil {
		b.err = err
	}
	b.more.Broadcast()
}

func (b *outBuffer) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.chunks) == 0 && b.err == nil && !b.gone {
		b.more.Wait()
	}
	if b.gone {
		return 0, io.ErrClosedPipe
	}
	if len(b.chunks) == 0 {
		return 0, b.err
	}
	n := copy(p, b.chunks[0])
	if n == len(b.chunks[0]) {
		b.chunks[0] = nil
		b.chunks = b.chunks[1:]
	} else {
		b.chunks[0] = b.chunks[0][n:]
	}
	b.size -= n
	return n, nil
}

// Close lets go of the output: the writer stops.
func (b *outBuffer) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gone = true
	b.chunks, b.size = nil, 0
	b.more.Broadcast()
	return nil
}
