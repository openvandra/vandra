package app

import (
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/binary"
	"io"
	"os"
	"slices"
)

// An upload's state file is what a later attempt resumes from: how many
// bytes are written, a SHA-256 over the rest, the state of the hash that
// names the file, and the hashes of the chunks written.

// resume takes up the partial file from its last checkpoint, or from the
// start if it has none that holds: a state file that is not whole, or
// whose last chunks the partial file no longer has.
func (up *upload) resume() error {
	up.h = sha256.New()
	if at, st, hashes, ok := up.readState(); ok && up.unchanged(at, hashes) &&
		up.h.(encoding.BinaryUnmarshaler).UnmarshalBinary(st) == nil {
		up.at, up.saved, up.held, up.hashes = at, at, at, hashes
		return up.f.Truncate(int64(at))
	}
	up.h, up.hashes = sha256.New(), nil
	return up.f.Truncate(0)
}

// readState reads the state file, ok only if it is whole and fits the
// upload.
func (up *upload) readState() (at uint64, st []byte, hashes [][32]byte, ok bool) {
	data, err := os.ReadFile(up.statePath())
	if err != nil || len(data) < 8+32 {
		return 0, nil, nil, false
	}
	at, check, rest := binary.BigEndian.Uint64(data), data[8:40], data[40:]
	if sum := stateSum(data[:8], rest); !bytes.Equal(sum[:], check) {
		return 0, nil, nil, false
	}
	chunk := uint64(blobChunk)
	n := blobChunks(at)
	if at > up.size || at%chunk != 0 && at != up.size || uint64(len(rest)) < 32*n {
		return 0, nil, nil, false
	}
	st, list := rest[:uint64(len(rest))-32*n], rest[uint64(len(rest))-32*n:]
	hashes = make([][32]byte, n)
	for i := range hashes {
		hashes[i] = [32]byte(list[32*i:])
	}
	return at, st, hashes, true
}

func stateSum(at, rest []byte) [32]byte {
	h := sha256.New()
	h.Write(at)
	h.Write(rest)
	return [32]byte(h.Sum(nil))
}

// unchanged says the partial file has the last chunks the state names,
// those written since the checkpoint before it, as they were: what came
// before was synced before that checkpoint was kept.
// Bytes synced before then and spoiled since on disk are not caught.
func (up *upload) unchanged(at uint64, hashes [][32]byte) bool {
	info, err := up.f.Stat()
	if err != nil || uint64(info.Size()) < at {
		return false
	}
	chunk := uint64(blobChunk)
	buf := make([]byte, min(chunk, at))
	for i := (at - min(at, checkpointEvery)) / chunk; i < uint64(len(hashes)); i++ {
		p := buf[:min(chunk, at-i*chunk)]
		if _, err := up.f.ReadAt(p, int64(i*chunk)); err != nil && err != io.EOF {
			return false
		}
		if sha256.Sum256(p) != hashes[i] {
			return false
		}
	}
	return true
}

// checkpoint makes what is written so far what a later attempt resumes
// from: its bytes synced first, then the state.
func (up *upload) checkpoint() error {
	if err := up.f.Sync(); err != nil {
		return err
	}
	if up.u.use.afterCheckpoint != nil {
		up.u.use.afterCheckpoint()
	}
	st, err := up.h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return err
	}
	at := binary.BigEndian.AppendUint64(nil, up.at)
	rest := slices.Grow(st, 32*len(up.hashes))
	for i := range up.hashes {
		rest = append(rest, up.hashes[i][:]...)
	}
	sum := stateSum(at, rest)
	data := append(append(at, sum[:]...), rest...)
	if err := writeFile(up.u.partialDir(), up.statePath(), data); err != nil {
		return err
	}
	up.saved = up.at
	return nil
}
