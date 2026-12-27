package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
)

const (
	// refPrefix starts the names of files shown from where they are.
	refPrefix = "ref/"
)

// maxRefs bounds the files the store refers to; past it, those least
// recently shown or read go first.
var maxRefs = 256

// fileRef is a file shown from where it is, as it was when shown.
type fileRef struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
	ID      fileID `json:"id"`
}

// stampFile is fileStamp; tests take the systems that tell none.
var stampFile = fileStamp

// fileID tells a file apart from another put in its place, and from
// itself changed in place with its time of change put back.
type fileID struct {
	Dev    uint64 `json:"dev"`
	Inode  uint64 `json:"ino"`
	Change int64  `json:"ctime"`
}

// refOf is the file f opened at path as it is now; stamped, whether the
// system tells its fileID. Unstamped, a reference is hashed as it is
// shown, for its chunks' hashes to tell it apart.
func refOf(path string, f *os.File, info os.FileInfo) (ref fileRef, stamped bool) {
	id, stamped := stampFile(f, info)
	return fileRef{Path: path, Size: info.Size(), ModTime: info.ModTime().UnixNano(), ID: id}, stamped
}

// is says whether f, opened, is the file as it was shown.
func (r fileRef) is(f *os.File, info os.FileInfo) bool {
	now, _ := refOf(r.Path, f, info)
	return now == r
}

// reopen opens the file a reference is to, if it is still the file as it was
// shown and may still be read: what is private can change after it is shown.
func (u uploads) reopen(ctx context.Context, r fileRef) (*os.File, os.FileInfo, error) {
	_, f, info, err := u.app.openReadable(ctx, r.Path)
	if err != nil {
		if rejectionCode(err) != "forbidden" {
			err = gone()
		}
		return nil, nil, err
	}
	if !r.is(f, info) {
		_ = f.Close()
		return nil, nil, gone()
	}
	return f, info, nil
}

func (u uploads) refsDir() string { return filepath.Join(u.dir, "refs") }

// refHashesPath is where the hash list of the reference id is kept: apart
// from the uploads', whose names a reference's may share, as a file's
// bytes can be another's hash list.
func (u uploads) refHashesPath(id string) string { return filepath.Join(u.refsDir(), "hashes", id) }

func (u uploads) refHashes(id string, n uint64) [][32]byte {
	return readHashesAt(u.refHashesPath(id), n)
}

// refer keeps a reference to the file f opened at path, too large to
// copy, reading none of it where the system tells the file's fileID: its
// id names the file as it is, so the same file shown again, unchanged,
// is the same reference, hashed once. Where the system tells none, f is
// hashed at once, and its id is its bytes' digest: other bytes shown
// from the same path are another reference.
func (u uploads) refer(ctx context.Context, path string, f *os.File, info os.FileInfo) (string, error) {
	if uint64(info.Size()) > uint64(maxKept) {
		return "", errors.New("larger than a file shown may be")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	r, stamped := refOf(abs, f, info)
	ref, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	var hashes [][32]byte
	var digest [32]byte
	if stamped {
		digest = sha256.Sum256(ref)
	} else {
		if digest, hashes, err = state.HashBlob(ctx, f, uint64(info.Size()), blobChunk); err != nil {
			return "", err
		}
		if after, err := f.Stat(); err != nil || !r.is(f, after) {
			return "", errors.New("the file changed while it was read")
		}
	}
	id := hex.EncodeToString(digest[:])
	dir := u.refsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	at := filepath.Join(dir, id)
	if _, err := os.Stat(at); err == nil && stamped {
		now := time.Now()
		_ = os.Chtimes(at, now, now)
	} else if err := writeFile(dir, at, ref); err != nil {
		return "", err
	}
	if hashes != nil {
		if err := u.keepRefHashes(id, hashes); err != nil {
			return "", err
		}
	}
	u.trimRefs(id)
	return id, nil
}

// keepRefHashes keeps the hash list of the reference id, holding its size
// of the disk in the ledger uploads hold it in while it is written: up to
// 2 MiB, refused as full where it would leave too little free. It is named
// under the lock trimRefs takes, and only while the reference is there:
// one let go of meanwhile fails as gone, its list not kept.
func (u uploads) keepRefHashes(id string, hashes [][32]byte) error {
	n := uint64(32 * len(hashes))
	c := u.use
	c.mu.Lock()
	err := u.admit(n)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	defer func() {
		c.mu.Lock()
		c.disk -= n
		c.mu.Unlock()
	}()
	path := u.refHashesPath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".new-")
	if err != nil {
		return err
	}
	_, err = tmp.Write(hashBytes(hashes))
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		if _, serr := os.Lstat(filepath.Join(u.refsDir(), id)); serr != nil {
			err = gone()
		}
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// readRef reads the file reference id names; false if there is none.
func (u uploads) readRef(id string) (fileRef, bool, error) {
	data, err := os.ReadFile(filepath.Join(u.refsDir(), id))
	if errors.Is(err, os.ErrNotExist) {
		return fileRef{}, false, nil
	}
	if err != nil {
		return fileRef{}, false, err
	}
	var ref fileRef
	if err := json.Unmarshal(data, &ref); err != nil {
		return fileRef{}, false, err
	}
	return ref, true, nil
}

// gone is the failure of a read of a file shown from where it is that is
// no longer as it was.
func gone() error {
	return &state.Rejection{Code: "gone", Message: "the file changed or is gone"}
}

// unprepared is the failure of a read of a file shown from where it is
// that is yet to be hashed: command "shown.prepare" hashes it.
func unprepared() error {
	return &state.Rejection{Code: "unprepared", Message: "the file is yet to be prepared"}
}

// openRef opens the file reference id names, if it is prepared and still
// as it was shown; each chunk is checked against its hash before it is
// given out.
func (u uploads) openRef(ctx context.Context, id string) (state.BlobReader, bool, error) {
	ref, ok, err := u.readRef(id)
	if err != nil || !ok {
		return nil, false, err
	}
	f, _, err := u.reopen(ctx, ref)
	if err != nil {
		return nil, false, err
	}
	hashes := u.refHashes(id, blobChunks(uint64(ref.Size)))
	if hashes == nil {
		_ = f.Close()
		return nil, false, unprepared()
	}
	now := time.Now()
	_ = os.Chtimes(filepath.Join(u.refsDir(), id), now, now)
	return newVerifiedBlob(f, uint64(ref.Size), state.BlobDigest(hashes), hashes), true, nil
}

// prepared says whether the file reference id names is hashed already.
func (u uploads) prepared(id string, size uint64) bool {
	return u.refHashes(id, blobChunks(size)) != nil
}

// prepareRef hashes the file reference id names, if it is still as it
// was shown, and keeps its hash list beside it; progress is told the
// bytes hashed as they are. A file changed or gone fails as gone, before
// or after it is read.
func (u uploads) prepareRef(ctx context.Context, id string, progress func(uint64)) error {
	ref, ok, err := u.readRef(id)
	if err != nil {
		return err
	}
	if !ok {
		return gone()
	}
	if u.prepared(id, uint64(ref.Size)) {
		return nil
	}
	f, _, err := u.reopen(ctx, ref)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	digest, hashes, err := state.HashBlob(ctx, &countingReader{r: f, read: progress}, uint64(ref.Size), blobChunk)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if after, serr := f.Stat(); serr != nil || !ref.is(f, after) {
		return gone()
	}
	still, _, serr := u.reopen(ctx, ref)
	if serr != nil {
		return serr
	}
	_ = still.Close()
	if err != nil {
		return err
	}
	// Unstamped, a reference is named by its bytes' digest: other bytes
	// are another file.
	if ref.ID == (fileID{}) && hex.EncodeToString(digest[:]) != id {
		return gone()
	}
	return u.keepRefHashes(id, hashes)
}

// countingReader tells read the bytes read through it so far.
type countingReader struct {
	r    io.ReaderAt
	n    uint64
	read func(uint64)
}

func (c *countingReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.r.ReadAt(p, off)
	c.n += uint64(n)
	c.read(c.n)
	return n, err
}

// trimRefs lets go of the references least recently shown or read past
// maxRefs, but never keep.
func (u uploads) trimRefs(keep string) {
	u.use.mu.Lock()
	defer u.use.mu.Unlock()
	u.sweep(time.Now())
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
		_ = os.Remove(u.refHashesPath(r.id))
	}
}
