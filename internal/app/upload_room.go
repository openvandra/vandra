package app

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
)

// storeUse is what of the uploads store is in use: the room held for the
// copies being made, and the files being read. It is shared by all of
// the store's values.
type storeUse struct {
	mu sync.Mutex
	inbound
	reserved int64
	reading  map[string]int
	// opened and released, set by tests, are called once open has a file,
	// and once room held is let go of.
	opened, released func()
}

// reserve holds n bytes for a copy about to be made: of the budget, first
// letting go of the files least recently used until those kept, the room
// held already and n fit, those being read kept; and of the disk, as
// uploads hold it. A *state.Rejection says why it cannot.
func (u uploads) reserve(n int64) error {
	c := u.use
	c.mu.Lock()
	defer c.mu.Unlock()
	if !u.evict(c.reserved+n, "") {
		return &state.Rejection{Code: "busy", Message: "the Node is keeping other files; try again"}
	}
	if err := u.admit(uint64(n)); err != nil {
		return err
	}
	c.reserved += n
	return nil
}

func (u uploads) release(n int64) {
	u.use.mu.Lock()
	u.use.reserved -= n
	u.use.disk -= uint64(n)
	u.use.mu.Unlock()
	if u.use.released != nil {
		u.use.released()
	}
}

// trim lets go of the least recently used files past the budget, with
// the room held for copies, but never keep.
func (u uploads) trim(keep string) {
	u.use.mu.Lock()
	defer u.use.mu.Unlock()
	u.evict(u.use.reserved, keep)
}

// openReading opens the file id and marks it read, under the lock
// eviction takes, so it is not let go of from its open till the
// function returned is called.
func (u uploads) openReading(id string) (*os.File, func(), error) {
	c := u.use
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := os.Open(filepath.Join(u.dir, id))
	if err != nil {
		return nil, nil, err
	}
	if c.reading == nil {
		c.reading = map[string]int{}
	}
	c.reading[id]++
	var once sync.Once
	return f, func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.reading[id]--; c.reading[id] == 0 {
				delete(c.reading, id)
			}
		})
	}, nil
}

// publish names the copy at tmp, with its hash list, as the file id,
// under the lock eviction takes. If the store has the file already, a
// reader may hold it: it is kept, as used now, and the copy removed,
// rather than one put in its place that the store would no longer see.
// Either way tmp is gone once it returns nil.
func (u uploads) publish(tmp, id string, hashes [][32]byte) error {
	u.use.mu.Lock()
	defer u.use.mu.Unlock()
	return u.publishing(tmp, id, hashes)
}

// publishing is publish, under the lock eviction takes.
func (u uploads) publishing(tmp, id string, hashes [][32]byte) error {
	path := filepath.Join(u.dir, id)
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if err := os.Remove(tmp); err != nil {
			return err
		}
		u.touch(id)
		if u.readHashes(id, uint64(len(hashes))) != nil {
			return nil
		}
		return u.keepHashes(id, hashes)
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if err := u.keepHashes(id, hashes); err != nil {
		return err
	}
	u.touch(id)
	return nil
}

// evict lets go of the files least recently used, but never keep nor
// those being read, until those left and room fit the budget, and says
// whether they do. It runs under u.use.mu.
func (u uploads) evict(room int64, keep string) bool {
	entries, err := os.ReadDir(u.dir)
	if err != nil && !os.IsNotExist(err) {
		return false
	}
	type kept struct {
		id   string
		size int64
		used time.Time
	}
	var files []kept
	var total int64
	now := time.Now()
	for _, e := range entries {
		// A file a message may still name is held out of the budget.
		if !validUpload(e.Name()) || u.pinned(e.Name(), now) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, kept{e.Name(), info.Size(), info.ModTime()})
		total += info.Size()
	}
	slices.SortFunc(files, func(a, b kept) int { return a.used.Compare(b.used) })
	for _, f := range files {
		if total+room <= u.limit {
			break
		}
		if f.id == keep || u.use.reading[f.id] > 0 {
			continue
		}
		_ = os.RemoveAll(filepath.Join(u.dir, "named", f.id))
		_ = os.Remove(u.hashesPath(f.id))
		_ = os.Remove(u.pinPath(f.id))
		if os.Remove(filepath.Join(u.dir, f.id)) == nil {
			total -= f.size
		}
	}
	return total+room <= u.limit
}
