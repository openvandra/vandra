package agentprocess

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// A holder and the Node talk in frames: a kind byte, a big-endian length
// and that many bytes.
const (
	// From the Node.
	frameResize    = 'z' // changes a PTY's columns and rows
	frameWritePart = 'a' // buffered input, committed by the following frameWrite
	frameWrite     = 'w' // bytes for the agent's input
	frameMark      = 'm' // the logs start again here, as a turn starts
	frameTag       = 'g' // replaces what the Node keeps with the agent
	frameClose     = 'c' // closes the agent's input
	frameTerm      = 't' // asks the agent's tree to stop
	frameKill      = 'k' // kills the agent's tree
	frameQuit      = 'q' // the Node has seen the exit: the holder may go
	framePin       = 'p' // a key, a zero byte and output to keep until unpinned
	frameUnpin     = 'u' // the key of output no longer to keep

	// From the holder.
	frameHello  = 'h' // what it holds, as JSON
	frameInput  = 'i' // input written since the mark
	frameOutput = 'o' // output: since the mark first, then as it comes
	frameExit   = 'x' // how the agent ended, as JSON
)

// holdVersion changes whenever frames change meaning; a Node attaches only
// to holders of its own version.
const holdVersion = 1

// maxChunk bounds one frame's bytes.
const maxChunk = 1 << 20

// maxAtomicInput bounds an input message assembled before forwarding.
const maxAtomicInput = 64 << 20

func writeFrame(w io.Writer, kind byte, b []byte) error {
	if len(b) > maxChunk {
		return fmt.Errorf("hold: frame of %d bytes", len(b))
	}
	var head [5]byte
	head[0] = kind
	binary.BigEndian.PutUint32(head[1:], uint32(len(b)))
	if _, err := w.Write(head[:]); err != nil {
		return err
	}
	_, err := w.Write(b)
	return err
}

// writeChunks writes b as frames of kind, at least one.
func writeChunks(w io.Writer, kind byte, b []byte) error {
	for {
		n := min(len(b), maxChunk)
		if err := writeFrame(w, kind, b[:n]); err != nil {
			return err
		}
		b = b[n:]
		if len(b) == 0 {
			return nil
		}
	}
}

// writeInput commits one whole input message only after its last frame arrives.
func writeInput(w io.Writer, b []byte) error {
	if len(b) > maxAtomicInput {
		return errors.New("hold: input message too long")
	}
	for len(b) > maxChunk {
		if err := writeFrame(w, frameWritePart, b[:maxChunk]); err != nil {
			return err
		}
		b = b[maxChunk:]
	}
	return writeFrame(w, frameWrite, b)
}

var errFrame = errors.New("hold: frame too long")

func readFrame(r io.Reader) (byte, []byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > maxChunk {
		return 0, nil, errFrame
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, nil, err
	}
	return head[0], b, nil
}
