package app

import (
	"context"
	"crypto/sha256"
	"io"
	"os"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// UploadChunkSize is the chunk size used for hashing and streaming uploads.
func UploadChunkSize() int { return blobChunk }

// MaxUploadSize is the largest single upload the protocol allows.
func MaxUploadSize() uint64 { return protocolMaxBlob }

// UploadAsDevice stores a file in the Node's upload store for device, a
// permanent member of the Network, using the same authorization and
// bounded chunked upload sink as a keywire device upload. Authorization
// is re-checked during transfer, on any failure exit, and after disk
// sync before publishing; revocation removes all partial files.
func (a *App) UploadAsDevice(ctx context.Context, device keywire.Key, size uint64, digest [32]byte, r io.Reader) (string, error) {
	peer := keywire.Peer{Key: device, Role: keywire.RoleMember}
	checkAuth := func() error {
		if a.Devices == nil || !a.pairedForGood(peer) {
			return &localCallError{Code: "forbidden", Message: "a permanent device is required"}
		}
		if err := a.Authorize(ctx, state.AuthRequest{Peer: peer, Kind: state.KindWriteBlob, Name: uploadPrefix}); err != nil {
			return localError(err)
		}
		return nil
	}
	if err := checkAuth(); err != nil {
		return "", err
	}
	up, err := a.up().begin(size, digest)
	if err != nil {
		return "", localError(err)
	}
	// Every failure path after begin goes through failUpload so revocation
	// always discards partial data, while ordinary failures keep checkpoints.
	failUpload := func(cause error) (string, error) {
		if authErr := checkAuth(); authErr != nil {
			up.discard()
			return "", authErr
		}
		up.Abort(ctx)
		return "", localError(cause)
	}

	held := blobChunks(up.Held())
	nChunks := blobChunks(size)
	hashes := make([][32]byte, 0, nChunks)
	buf := make([]byte, min(uint64(blobChunk), max(size, 1)))
	var written uint64
	for i := uint64(0); written < size; i++ {
		if err := ctx.Err(); err != nil {
			return failUpload(err)
		}
		if err := checkAuth(); err != nil {
			return failUpload(err)
		}
		want := int(min(uint64(blobChunk), size-written))
		if _, err := io.ReadFull(r, buf[:want]); err != nil {
			return failUpload(&localCallError{Code: "invalid", Message: "upload ended before declared size"})
		}
		if err := checkAuth(); err != nil {
			return failUpload(err)
		}
		chunk := buf[:want]
		hashes = append(hashes, sha256.Sum256(chunk))
		if i >= held {
			if err := up.WriteChunk(ctx, i, chunk); err != nil {
				return failUpload(err)
			}
		}
		written += uint64(want)
	}
	if state.BlobDigest(hashes) != digest {
		return failUpload(&localCallError{Code: "invalid", Message: "upload digest does not match file bytes"})
	}
	blob, err := up.commitChecked(hashes, checkAuth)
	if err != nil {
		return "", localError(err)
	}
	return blob, nil
}

// discard ends an unauthorized upload and removes its partial file and
// resume checkpoint instead of keeping them on disk.
func (up *upload) discard() {
	defer up.end()
	_ = up.f.Close()
	_ = os.Remove(up.path)
	_ = os.Remove(up.statePath())
}
