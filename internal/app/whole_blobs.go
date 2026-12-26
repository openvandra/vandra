package app

import (
	"bytes"
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// blobChunk is the chunk size the State streams blobs in: its default,
// which the Node keeps.
var blobChunk = state.DefaultLimits().ChunkSize

// wholeSource reads a blob whole, as Vandra's blobs are small enough to.
type wholeSource interface {
	ReadBlob(ctx context.Context, peer keywire.Peer, name string, variant []byte) ([]byte, bool, error)
}

// wholeBlobs serves a wholeSource as the State's BlobSource.
type wholeBlobs struct{ src wholeSource }

func (w wholeBlobs) OpenBlob(ctx context.Context, peer keywire.Peer, name string, variant []byte) (state.BlobReader, bool, error) {
	data, ok, err := w.src.ReadBlob(ctx, peer, name, variant)
	if err != nil || !ok {
		return nil, ok, err
	}
	size := uint64(len(data))
	r := bytes.NewReader(data)
	digest, hashes, err := state.HashBlob(ctx, r, size, blobChunk)
	if err != nil {
		return nil, false, err
	}
	return &wholeBlob{Reader: r, size: size, digest: digest, hashes: hashes}, true, nil
}

type wholeBlob struct {
	*bytes.Reader
	size   uint64
	digest [32]byte
	hashes [][32]byte
}

func (b *wholeBlob) Size() uint64       { return b.size }
func (b *wholeBlob) Digest() [32]byte   { return b.digest }
func (b *wholeBlob) Hashes() [][32]byte { return b.hashes }
func (b *wholeBlob) Close() error       { return nil }

// wholeSink keeps a blob written whole.
type wholeSink interface {
	// MaxBlob bounds the blob peer may write under prefix; a negative
	// bound takes none, and a *state.Rejection refuses peer.
	MaxBlob(ctx context.Context, peer keywire.Peer, prefix string) (int64, error)
	WriteBlob(ctx context.Context, peer keywire.Peer, prefix string, data []byte) (string, error)
}

// wholeWrites takes a blob chunk by chunk and hands it to a wholeSink
// once it is all verified. An upload cut short starts again.
type wholeWrites struct{ sink wholeSink }

func (w wholeWrites) BeginBlob(ctx context.Context, peer keywire.Peer, prefix string, size uint64, _ [32]byte) (state.BlobUpload, error) {
	most, err := w.sink.MaxBlob(ctx, peer, prefix)
	if err != nil {
		return nil, err
	}
	if most < 0 || size > uint64(most) {
		return nil, &state.Rejection{Code: "too_large", Message: "the blob is larger than its sink takes"}
	}
	return &wholeUpload{sink: w.sink, peer: peer, prefix: prefix, data: make([]byte, 0, size)}, nil
}

type wholeUpload struct {
	sink   wholeSink
	peer   keywire.Peer
	prefix string
	data   []byte
}

func (u *wholeUpload) Held() uint64 { return 0 }

func (u *wholeUpload) WriteChunk(_ context.Context, _ uint64, data []byte) error {
	u.data = append(u.data, data...)
	return nil
}

func (u *wholeUpload) Commit(ctx context.Context, _ [][32]byte) (string, error) {
	return u.sink.WriteBlob(ctx, u.peer, u.prefix, u.data)
}

func (u *wholeUpload) Abort(context.Context) { u.data = nil }
