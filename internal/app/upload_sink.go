package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
)

// protocolMaxBlob is the largest blob keywire's protocol carries,
// MaxBlobChunks chunks: 64 GiB at the State's 1 MiB chunks. Files sent
// are bounded by it only because the protocol is; a keywire release
// without the bound lifts it.
var protocolMaxBlob = uint64(state.MaxBlobChunks) * uint64(blobChunk)

const (
	// diskMargin is the free space an upload leaves on the Node's disk:
	// one that would leave less is refused as full.
	diskMargin = 1 << 30
	// uploadHold is how long a file sent is held out of the store's budget
	// since it was last used: written, or named by a message. A client
	// keeps a message this long before it asks the user to send it again.
	uploadHold = 24 * time.Hour
	// checkpointEvery is how much of an upload is written between the
	// points it resumes from should the Node stop; one cut short resumes
	// from where it was.
	checkpointEvery = 64 << 20
)

// inbound is what of the uploads store clients are writing, under
// storeUse's lock.
type inbound struct {
	// writing are the uploads under way, by their partial file's name.
	writing map[string]bool
	// disk is the space held on the store's disk for what uploads and
	// copies under way have yet to write: one ledger for both, apart from
	// the budget, which bounds only what is kept.
	disk uint64
	// free, set by tests, says how much space dir's disk has free.
	free func(dir string) (uint64, error)
	// attaching, reclaiming, afterSync, afterCheckpoint, and beforePublishLock
	// are hooks set by tests.
	attaching, reclaiming, afterSync, afterCheckpoint, beforePublishLock func()
}

// uploadSink keeps the files clients write to send: streamed to disk a
// chunk at a time, resumed from what is kept after a cut, and named by
// the SHA-256 of their bytes once whole.
type uploadSink struct{ a *App }

func (s uploadSink) BeginBlob(_ context.Context, _ keywire.Peer, _ string, size uint64, digest [32]byte) (state.BlobUpload, error) {
	return s.a.up().begin(size, digest)
}

// keepUpload keeps data as a file sent, as a client writing it would.
func (a *App) keepUpload(ctx context.Context, data []byte) (string, error) {
	return a.up().write(ctx, data)
}

func (u uploads) partialDir() string       { return filepath.Join(u.dir, "partial") }
func (u uploads) pinPath(id string) string { return filepath.Join(u.dir, "pins", id) }

// begin starts, or takes up again, an upload of size bytes whose blob
// digest is digest, holding the disk space it has yet to write.
func (u uploads) begin(size uint64, digest [32]byte) (*upload, error) {
	if u.dir == "" {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node keeps no files"}
	}
	if size > protocolMaxBlob {
		return nil, &state.Rejection{Code: "too_large", Message: "the file is larger than the protocol carries"}
	}
	if err := os.MkdirAll(u.partialDir(), 0o700); err != nil {
		return nil, err
	}
	key := hex.EncodeToString(digest[:]) + "-" + strconv.FormatUint(size, 10)
	c := u.use
	c.mu.Lock()
	defer c.mu.Unlock()
	u.sweep(time.Now())
	if c.writing[key] {
		return nil, &state.Rejection{Code: "busy", Message: "the file is being sent already"}
	}
	path := filepath.Join(u.partialDir(), key)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	up := &upload{u: u, key: key, path: path, f: f, size: size}
	if err := up.resume(); err != nil {
		_ = f.Close()
		return nil, err
	}
	need := size - up.at
	if err := u.admit(need); err != nil {
		_ = f.Close()
		if up.at == 0 {
			_ = os.Remove(path)
		}
		return nil, err
	}
	if c.writing == nil {
		c.writing = map[string]bool{}
	}
	c.writing[key] = true
	up.room = need
	return up, nil
}

// admit holds n bytes of the store's disk for a write about to be made,
// beside what is held already, so long as diskMargin is left free; a
// full rejection if it is not. It runs under storeUse's lock.
func (u uploads) admit(n uint64) error {
	c := u.use
	// The disk is measured where the store is, made first on a new Node.
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return err
	}
	free := diskFree
	if c.free != nil {
		free = c.free
	}
	avail, err := free(u.dir)
	if err != nil {
		return err
	}
	want := c.disk + n + diskMargin
	// Files the budget would let go of are let go of to make room, those
	// no message may still name, before anything is refused.
	if avail < want && u.reclaim(want-avail) {
		if avail, err = free(u.dir); err != nil {
			return err
		}
	}
	if avail < want {
		return &state.Rejection{Code: "full", Message: fmt.Sprintf("the Node's disk has no room for this file: it needs %d MB more free", (want-avail)>>20+1)}
	}
	c.disk += n
	return nil
}

// reclaim lets go of the files least recently used, but those pinned or
// being read, until they free n bytes or none is left, and says whether
// it let go of any. It runs under storeUse's lock.
func (u uploads) reclaim(n uint64) bool {
	entries, _ := os.ReadDir(u.dir)
	type kept struct {
		id   string
		size uint64
		used time.Time
	}
	var files []kept
	now := time.Now()
	for _, e := range entries {
		if !validUpload(e.Name()) || u.pinned(e.Name(), now) || u.use.reading[e.Name()] > 0 {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, kept{e.Name(), uint64(info.Size()), info.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b kept) int { return a.used.Compare(b.used) })
	if u.use.reclaiming != nil {
		u.use.reclaiming()
	}
	var freed uint64
	for _, f := range files {
		if freed >= n {
			break
		}
		_ = os.RemoveAll(filepath.Join(u.dir, "named", f.id))
		_ = os.Remove(u.hashesPath(f.id))
		_ = os.Remove(u.pinPath(f.id))
		if os.Remove(filepath.Join(u.dir, f.id)) == nil {
			freed += f.size
		}
	}
	return freed > 0
}

// sweep removes what uploads let go of long ago left: partial files and
// pins of files gone; and what references left: hash lists of references
// gone, and those cut short in their writing. It runs under storeUse's
// lock.
func (u uploads) sweep(now time.Time) {
	old := func(dir string, gone func(name string) bool) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			info, err := e.Info()
			if err == nil && now.Sub(info.ModTime()) > uploadHold && gone(e.Name()) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	old(u.partialDir(), func(name string) bool { return !u.use.writing[strings.TrimSuffix(name, ".state")] })
	old(filepath.Join(u.dir, "pins"), func(id string) bool {
		_, err := os.Lstat(filepath.Join(u.dir, id))
		return errors.Is(err, os.ErrNotExist)
	})
	old(filepath.Join(u.refsDir(), "hashes"), func(id string) bool {
		_, err := os.Lstat(filepath.Join(u.refsDir(), id))
		return strings.HasPrefix(id, ".new-") || errors.Is(err, os.ErrNotExist)
	})
}

// pin holds the file id out of the budget for uploadHold from now. It runs
// under storeUse's lock, which eviction and reclaim take to see pins.
func (u uploads) pin(id string) error {
	path := u.pinPath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	now := time.Now()
	if err := os.Chtimes(path, now, now); err == nil || !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(path, nil, 0o600)
}

// pinned says the file id is held out of the budget at now.
func (u uploads) pinned(id string, now time.Time) bool {
	info, err := os.Stat(u.pinPath(id))
	return err == nil && now.Sub(info.ModTime()) < uploadHold
}

// write keeps data whole as an upload.
func (u uploads) write(ctx context.Context, data []byte) (string, error) {
	r := bytes.NewReader(data)
	digest, hashes, err := state.HashBlob(ctx, r, uint64(len(data)), blobChunk)
	if err != nil {
		return "", err
	}
	up, err := u.begin(uint64(len(data)), digest)
	if err != nil {
		return "", err
	}
	// From the first chunk not held: when the whole is, none.
	for i := blobChunks(up.Held()); i*uint64(blobChunk) < uint64(len(data)); i++ {
		start := i * uint64(blobChunk)
		if err := up.WriteChunk(ctx, i, data[start:min(start+uint64(blobChunk), uint64(len(data)))]); err != nil {
			up.Abort(ctx)
			return "", err
		}
	}
	return up.Commit(ctx, hashes)
}

// upload is one attempt at an upload: its bytes are written to a partial
// file and hashed as they come, and the hash's state kept beside it at
// each checkpoint, so that a later attempt resumes from it.
type upload struct {
	u         uploads
	key, path string
	f         *os.File
	h         hash.Hash
	size      uint64
	at, saved uint64
	room      uint64
	held      uint64
	// hashes are those of the chunks written, kept with the hash's state.
	hashes [][32]byte
}

func (up *upload) statePath() string { return up.path + ".state" }

func (up *upload) Held() uint64 { return up.held }

func (up *upload) WriteChunk(_ context.Context, _ uint64, data []byte) error {
	if _, err := up.f.WriteAt(data, int64(up.at)); err != nil {
		return err
	}
	up.h.Write(data)
	up.hashes = append(up.hashes, sha256.Sum256(data))
	up.at += uint64(len(data))
	n := uint64(len(data))
	c := up.u.use
	c.mu.Lock()
	c.disk -= n
	c.mu.Unlock()
	up.room -= n
	if up.at/checkpointEvery > up.saved/checkpointEvery {
		return up.checkpoint()
	}
	return nil
}

// Commit names the file by the SHA-256 of its bytes, pinned as it is named
// under the lock eviction takes: neither is let go of before a message
// can name it, even should the store be letting go of the same bytes.
func (up *upload) Commit(_ context.Context, hashes [][32]byte) (string, error) {
	return up.commitChecked(hashes, nil)
}

func (up *upload) commitChecked(hashes [][32]byte, check func() error) (string, error) {
	defer up.end()
	err := up.f.Sync()
	if cerr := up.f.Close(); err == nil {
		err = cerr
	}
	if up.u.use.afterSync != nil {
		up.u.use.afterSync()
	}
	if err != nil {
		if check != nil {
			if authErr := check(); authErr != nil {
				_ = os.Remove(up.path)
				_ = os.Remove(up.statePath())
				return "", authErr
			}
		}
		return "", err
	}
	// Chunks resumed were hashed by an earlier attempt: should what was
	// kept of them not be the blob's, it is let go of, to start again.
	if !slices.Equal(up.hashes, hashes) {
		_ = os.Remove(up.path)
		_ = os.Remove(up.statePath())
		return "", errors.New("the partial file kept is not the blob's: it starts again")
	}
	id := hex.EncodeToString(up.h.Sum(nil))
	c := up.u.use
	if c.beforePublishLock != nil {
		c.beforePublishLock()
	}
	// Lock order: storeUse.mu -> Devices.Standing (leaf roster lock).
	// Device standing and revocation never acquire storeUse.mu, so checking
	// authorization under storeUse.mu before pin/publishing cannot deadlock.
	c.mu.Lock()
	if check != nil {
		if authErr := check(); authErr != nil {
			c.mu.Unlock()
			_ = os.Remove(up.path)
			_ = os.Remove(up.statePath())
			return "", authErr
		}
	}
	err = up.u.pin(id)
	if err == nil {
		err = up.u.publishing(up.path, id, hashes)
	}
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	_ = os.Remove(up.statePath())
	up.u.trim(id)
	return uploadPrefix + id, nil
}

// Abort keeps what was written for a later attempt.
func (up *upload) Abort(context.Context) {
	_ = up.abortChecked(nil)
}

// abortChecked finishes a failed upload while it still owns its key in
// writing. If check fails either before or after writing the checkpoint
// (Sync and state file), both the partial file and state file are removed
// before end releases ownership.
func (up *upload) abortChecked(check func() error) error {
	defer up.end()
	if check != nil {
		if authErr := check(); authErr != nil {
			_ = up.f.Close()
			_ = os.Remove(up.path)
			_ = os.Remove(up.statePath())
			return authErr
		}
	}
	_ = up.checkpoint()
	_ = up.f.Close()
	if check != nil {
		if authErr := check(); authErr != nil {
			_ = os.Remove(up.path)
			_ = os.Remove(up.statePath())
			return authErr
		}
	}
	return nil
}

// end lets go of the upload's place and the room it still holds.
func (up *upload) end() {
	c := up.u.use
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.writing, up.key)
	c.disk -= up.room
	up.room = 0
}

// hold finds the file id a message names and holds it as used now, under
// the lock eviction takes, so that it is not let go of once found. It
// returns the file's first bytes and its size.
func (u uploads) hold(id string) ([]byte, int64, error) {
	c := u.use
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := os.Open(filepath.Join(u.dir, id))
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	if c.attaching != nil {
		c.attaching()
	}
	head := make([]byte, 512)
	n, _ := f.Read(head)
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	u.touch(id)
	return head[:n], info.Size(), u.pin(id)
}
