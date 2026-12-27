package app

import (
	"context"
	"crypto/sha256"
	"io"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// UploadChunkSize is the chunk size used for hashing and streaming uploads.
func UploadChunkSize() int { return blobChunk }

// UploadAsDevice stores a file in the Node's upload store for device, a
// permanent member of the Network, using the same authorization and
// bounded chunked upload sink as a keywire device upload. It returns the
// "upload/<sha256>" blob name.
func (a *App) UploadAsDevice(ctx context.Context, device keywire.Key, size uint64, digest [32]byte, r io.Reader) (string, error) {
	peer := keywire.Peer{Key: device, Role: keywire.RoleMember}
	if a.Devices == nil || !a.pairedForGood(peer) {
		return "", &localCallError{Code: "forbidden", Message: "a permanent device is required"}
	}
	if err := a.Authorize(ctx, state.AuthRequest{Peer: peer, Kind: state.KindWriteBlob, Name: uploadPrefix}); err != nil {
		return "", localError(err)
	}
	up, err := a.up().begin(size, digest)
	if err != nil {
		return "", localError(err)
	}
	held := blobChunks(up.Held())
	nChunks := blobChunks(size)
	hashes := make([][32]byte, 0, nChunks)
	buf := make([]byte, min(uint64(blobChunk), max(size, 1)))
	var written uint64
	for i := uint64(0); written < size; i++ {
		if err := ctx.Err(); err != nil {
			up.Abort(ctx)
			return "", localError(err)
		}
		want := int(min(uint64(blobChunk), size-written))
		if _, err := io.ReadFull(r, buf[:want]); err != nil {
			up.Abort(ctx)
			return "", &localCallError{Code: "invalid", Message: "upload ended before declared size"}
		}
		chunk := buf[:want]
		hashes = append(hashes, sha256.Sum256(chunk))
		if i >= held {
			if err := up.WriteChunk(ctx, i, chunk); err != nil {
				up.Abort(ctx)
				return "", localError(err)
			}
		}
		written += uint64(want)
	}
	if state.BlobDigest(hashes) != digest {
		up.Abort(ctx)
		return "", &localCallError{Code: "invalid", Message: "upload digest does not match file bytes"}
	}
	blob, err := up.Commit(ctx, hashes)
	if err != nil {
		return "", localError(err)
	}
	return blob, nil
}
