package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/openvandra/keywire/go/state"
)

const (
	shareBlobs       = "share-blobs"
	shareChunk       = 256 << 10
	maxSnapshotBytes = 64 << 20
	maxSnapshotItems = 16384
)

func blobKey(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}
func putShareBlob(tx state.Tx, name string, data []byte) error {
	if len(data) > maxSnapshotBytes {
		return invalid("snapshot too large")
	}
	key := blobKey(name)
	b, _ := json.Marshal(len(data))
	if err := tx.Put(shareBlobs, key, b); err != nil {
		return err
	}
	for i := 0; i < len(data); i += shareChunk {
		if err := tx.Put(shareBlobs, fmt.Sprintf("%s/%d", key, i/shareChunk), data[i:min(i+shareChunk, len(data))]); err != nil {
			return err
		}
	}
	return nil
}
func readShareBlob(tx state.Tx, name string) ([]byte, bool, error) {
	key := blobKey(name)
	b, ok, err := tx.Get(shareBlobs, key)
	if err != nil || !ok {
		return nil, ok, err
	}
	var size int
	if err := json.Unmarshal(b, &size); err != nil {
		return nil, false, err
	}
	out := make([]byte, 0, size)
	for i := 0; i < size; i += shareChunk {
		b, _, err := tx.Get(shareBlobs, fmt.Sprintf("%s/%d", key, i/shareChunk))
		if err != nil {
			return nil, false, err
		}
		out = append(out, b...)
	}
	return out, true, nil
}
