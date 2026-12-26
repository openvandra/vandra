package app

import (
	"bytes"
	"context"
	"errors"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// boundSink keeps the last blob written, of at most most bytes.
type boundSink struct {
	most int64
	kept []byte
}

func (s *boundSink) MaxBlob(context.Context, keywire.Peer, string) (int64, error) { return s.most, nil }

func (s *boundSink) WriteBlob(_ context.Context, _ keywire.Peer, _ string, data []byte) (string, error) {
	s.kept = bytes.Clone(data)
	return "kept", nil
}

func TestWholeWritesBoundAndKeepABlob(t *testing.T) {
	ctx := context.Background()
	sink := &boundSink{most: int64(blobChunk) + 3}
	w := wholeWrites{sink}
	// A blob past the sink's bound, or a sink that takes none, is refused
	// before anything is held for it.
	for _, c := range []struct{ most, size int64 }{{sink.most, sink.most + 1}, {-1, 0}} {
		sink.most = c.most
		var r *state.Rejection
		if _, err := w.BeginBlob(ctx, keywire.Peer{}, uploadPrefix, uint64(c.size), [32]byte{}); !errors.As(err, &r) || r.Code != "too_large" {
			t.Fatalf("bound %d, size %d: got %v, want too_large", c.most, c.size, err)
		}
	}
	sink.most = int64(blobChunk) + 3
	data := bytes.Repeat([]byte("synthetic"), (blobChunk+3)/9+1)[:blobChunk+3]
	up, err := w.BeginBlob(ctx, keywire.Peer{}, uploadPrefix, uint64(len(data)), [32]byte{})
	if err != nil {
		t.Fatal(err)
	}
	if up.Held() != 0 {
		t.Fatal("a fresh upload holds bytes")
	}
	for i, c := range [][]byte{data[:blobChunk], data[blobChunk:]} {
		if err := up.WriteChunk(ctx, uint64(i), c); err != nil {
			t.Fatal(err)
		}
	}
	if name, err := up.Commit(ctx, nil); err != nil || name != "kept" || !bytes.Equal(sink.kept, data) {
		t.Fatalf("commit: %q, %v; kept %d of %d bytes", name, err, len(sink.kept), len(data))
	}
}
