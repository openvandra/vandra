package app

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// storeUse is what of the uploads store is in use: the room held for the
// copies being made, and the files being read. It is shared by all of
// the store's values.
type storeUse struct {
	mu       sync.Mutex
	reserved int64
	reading  map[string]int
}

// reserve holds n bytes of the budget for a copy about to be made, first
// letting go of the files least recently used until those kept, the room
// held already and n fit; false if they still do not, those being read
// kept.
func (u uploads) reserve(n int64) bool {
	c := u.use
	c.mu.Lock()
	defer c.mu.Unlock()
	if !u.evict(c.reserved+n, "") {
		return false
	}
	c.reserved += n
	return true
}

func (u uploads) release(n int64) {
	u.use.mu.Lock()
	defer u.use.mu.Unlock()
	u.use.reserved -= n
}

// trim lets go of the least recently used files past the budget, with
// the room held for copies, but never keep.
func (u uploads) trim(keep string) {
	u.use.mu.Lock()
	defer u.use.mu.Unlock()
	u.evict(u.use.reserved, keep)
}

// reading marks the file id read till the function it returns is called:
// it is not let go of meanwhile.
func (u uploads) reading(id string) func() {
	c := u.use
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reading == nil {
		c.reading = map[string]int{}
	}
	c.reading[id]++
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.reading[id]--; c.reading[id] == 0 {
			delete(c.reading, id)
		}
	}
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
	for _, e := range entries {
		if !validUpload(e.Name()) {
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
		if os.Remove(filepath.Join(u.dir, f.id)) == nil {
			total -= f.size
		}
	}
	return total+room <= u.limit
}
