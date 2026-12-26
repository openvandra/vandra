package bridge

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/openvandra/keywire/go/state"
)

// WriteChunked sends b as one message of a stream of them: its length,
// then itself in pieces a channel takes.
func WriteChunked(ctx context.Context, ch state.Channel, b []byte) error {
	head := binary.AppendUvarint(nil, uint64(len(b)))
	first := min(len(b), state.DefaultLimits().MaxChannelMessage-len(head))
	if err := ch.Send(ctx, append(head, b[:first]...)); err != nil {
		return err
	}
	for b = b[first:]; len(b) > 0; {
		n := min(len(b), state.DefaultLimits().MaxChannelMessage)
		if err := ch.Send(ctx, b[:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// ReadChunked reads one message WriteChunked sent, of at most limit bytes.
func ReadChunked(ctx context.Context, ch state.Channel, limit int) ([]byte, error) {
	first, err := ch.Recv(ctx)
	if err != nil {
		return nil, err
	}
	n, k := binary.Uvarint(first)
	if k <= 0 || n > uint64(limit) {
		return nil, fmt.Errorf("bridges: a message over %d bytes", limit)
	}
	b := make([]byte, 0, n)
	b = append(b, first[k:]...)
	for uint64(len(b)) < n {
		part, err := ch.Recv(ctx)
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, err
		}
		b = append(b, part...)
	}
	if uint64(len(b)) != n {
		return nil, errors.New("bridges: a message longer than it said")
	}
	return b, nil
}
