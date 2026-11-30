package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
)

const (
	// refPrefix starts the names of files shown from where they are.
	refPrefix = "ref/"
	// maxRefs bounds the files the store refers to; past it, those least
	// recently shown or read go first.
	maxRefs = 256
)

// fileRef is a file shown from where it is, as it was when shown.
type fileRef struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
}

func (u uploads) refsDir() string { return filepath.Join(u.dir, "refs") }

// refer keeps a reference to the file f, opened at path, too large to
// copy: its path, size, time of change and blob hash list, read through
// once. The id it returns is the hash list's digest.
func (u uploads) refer(ctx context.Context, path string, f *os.File, info os.FileInfo) (string, error) {
	if uint64(info.Size()) > uint64(maxKept) {
		return "", errors.New("larger than a file shown may be")
	}
	_, hashes, err := state.HashBlob(ctx, f, uint64(info.Size()), blobChunk)
	if err != nil {
		return "", err
	}
	if after, err := f.Stat(); err != nil || !sameFile(info, after) {
		return "", errors.New("the file changed while it was read")
	}
	digest := state.BlobDigest(hashes)
	id := hex.EncodeToString(digest[:])
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	ref, err := json.Marshal(fileRef{Path: abs, Size: info.Size(), ModTime: info.ModTime().UnixNano()})
	if err != nil {
		return "", err
	}
	dir := u.refsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := writeFile(dir, filepath.Join(dir, id), ref); err != nil {
		return "", err
	}
	if err := u.keepHashes(id, hashes); err != nil {
		return "", err
	}
	u.trimRefs(id)
	return id, nil
}

func sameFile(a, b os.FileInfo) bool {
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// gone is the failure of a read of a file shown from where it is that is
// no longer as it was.
func gone() error {
	return &state.Rejection{Code: "gone", Message: "the file changed or is gone"}
}

// openRef opens the file reference id names, if it is still as it was
// shown: the State checks each chunk read against its hash besides.
func (u uploads) openRef(id string) (state.BlobReader, bool, error) {
	data, err := os.ReadFile(filepath.Join(u.refsDir(), id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var ref fileRef
	if err := json.Unmarshal(data, &ref); err != nil {
		return nil, false, err
	}
	hashes := u.readHashes(id, blobChunks(uint64(ref.Size)))
	if hashes == nil {
		return nil, false, gone()
	}
	f, err := os.Open(ref.Path)
	if err != nil {
		return nil, false, gone()
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != ref.Size || info.ModTime().UnixNano() != ref.ModTime {
		_ = f.Close()
		return nil, false, gone()
	}
	now := time.Now()
	_ = os.Chtimes(filepath.Join(u.refsDir(), id), now, now)
	return &keptBlob{File: f, size: uint64(ref.Size), digest: state.BlobDigest(hashes), hashes: hashes}, true, nil
}

// trimRefs lets go of the references least recently shown or read past
// maxRefs, but never keep.
func (u uploads) trimRefs(keep string) {
	entries, err := os.ReadDir(u.refsDir())
	if err != nil || len(entries) <= maxRefs {
		return
	}
	type ref struct {
		id   string
		used time.Time
	}
	var refs []ref
	for _, e := range entries {
		if info, err := e.Info(); err == nil && validUpload(e.Name()) {
			refs = append(refs, ref{e.Name(), info.ModTime()})
		}
	}
	slices.SortFunc(refs, func(a, b ref) int { return a.used.Compare(b.used) })
	for _, r := range refs[:max(0, len(refs)-maxRefs)] {
		if r.id == keep {
			continue
		}
		_ = os.Remove(filepath.Join(u.refsDir(), r.id))
		_ = os.Remove(u.hashesPath(r.id))
	}
}
