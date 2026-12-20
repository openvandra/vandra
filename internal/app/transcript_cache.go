package app

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
)

const (
	// probeBytes is how much of each end of a file's indexed bytes tells
	// them from others.
	probeBytes = 4 << 10
	// usageWindow bounds the usage a read takes from the cache at once.
	usageWindow = 512
)

// load takes up what the cache kept of the index, if its files still hold
// the bytes it was read from. Files changed since are indexed again, under
// an epoch chained from the one kept.
func (x *index) load() {
	x.loaded = true
	if x.cache == nil {
		return
	}
	h, ok, err := x.cache.Head(x.key)
	if err != nil {
		x.cache = nil
		return
	}
	if !ok {
		return
	}
	// What is kept is replaced unless it is taken up.
	x.dirty = true
	if len(h.Segments) != len(x.segs) {
		return
	}
	if !x.unchanged(h.Segments) {
		x.epoch = h.Epoch
		x.rewritten()
		return
	}
	if h.Reindex {
		x.restoreOrigin(h)
		x.replay = &h
		x.based = !h.Tailed
		return
	}
	if x.meter != nil && x.meter.Resume(h.Meter) != nil || x.tasks.resume(h.Tasks) != nil {
		x.newMeter()
		_ = x.tasks.resume(nil)
		return
	}
	if h.Items > 0 {
		if x.last, x.marked, err = x.cache.Mark(x.key, h.Items-1); err != nil {
			x.newMeter()
			_ = x.tasks.resume(nil)
			x.cache = nil
			return
		}
	}
	for i, s := range h.Segments {
		x.segs[i].size, x.segs[i].full = s.Size, s.Full
		x.segs[i].probe, x.segs[i].probed = s.Probe, s.Size
	}
	x.restoreOrigin(h)
	x.items, x.saved, x.dirty = h.Items, h.Items, false
	x.agentTitle = TranscriptTitle(h.Title)
	if x.agentTitle != "" {
		title := x.agentTitle
		x.title.Store(&title)
		x.titled = true
	}
	x.takenUp = true
	x.based = !h.Tailed || x.segs[len(x.segs)-1].size >= h.Cut && x.copiedRead()
}

func (x *index) restoreOrigin(h TranscriptHead) {
	x.epoch, x.begun, x.chained = h.Epoch, h.Begun, h.Chained
	x.tailed, x.cut, x.base = h.Tailed, h.Cut, h.Start
	x.prev, x.prevBase = h.Prev, h.PrevStart
}

// copiedRead says whether each copied part is read whole.
func (x *index) copiedRead() bool {
	for _, s := range x.segs[:len(x.segs)-1] {
		if !s.full {
			return false
		}
	}
	return true
}

// unchanged reports whether the files still hold the bytes kept were read
// from: none shrank or holds other bytes, and no copied part found missing
// has come since.
func (x *index) unchanged(kept []TranscriptSegment) bool {
	for i, k := range kept {
		s := x.segs[i]
		st, err := os.Stat(s.path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if k.Size > 0 {
				return false
			}
			continue
		case err != nil || st.Size() < k.Size:
			return false
		case k.Size == 0:
			if k.Full && min(st.Size(), s.limit) > 0 {
				return false
			}
			continue
		}
		if p := probe(s.path, k.Size); p == nil || string(p) != string(k.Probe) {
			return false
		}
	}
	return true
}

// save keeps in the cache what was indexed since it last did. Should it
// fail, what is not kept stays in memory to be kept next time.
func (x *index) save() {
	if x.cache == nil || !x.dirty {
		return
	}
	h := TranscriptHead{Epoch: x.epoch, Begun: x.begun, Chained: x.chained, Items: x.items, Tailed: x.tailed, Cut: x.cut, Start: x.base, Prev: x.prev, PrevStart: x.prevBase}
	if x.meter != nil {
		h.Meter = x.meter.State()
	}
	h.Tasks = x.tasks.state()
	h.Title = x.agentTitle
	for i := range x.segs {
		s := &x.segs[i]
		if s.probed != s.size {
			s.probe, s.probed = probe(s.path, s.size), s.size
		}
		h.Segments = append(h.Segments, TranscriptSegment{Size: s.size, Full: s.full, Probe: s.probe})
	}
	if x.replay != nil {
		// A restart must verify the full original files, not just this chunk.
		h = *x.replay
		h.Items = x.items
	}
	if x.cache.Save(x.key, x.saved, h, x.marks, x.usage) != nil {
		return
	}
	x.saved, x.marks, x.dirty, x.unsaved = x.items, nil, false, 0
	clear(x.usage)
}

// probe tells the first size bytes of the file at path from other bytes by
// those at either end; nil if there are none or they cannot be read.
func probe(path string, size int64) []byte {
	if size <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	n := min(size, probeBytes)
	buf := make([]byte, 2*n)
	// A read short of either end is of a file that shrank.
	if m, _ := f.ReadAt(buf[:n], 0); int64(m) < n {
		return nil
	}
	if m, _ := f.ReadAt(buf[n:], size-n); int64(m) < n {
		return nil
	}
	sum := sha256.Sum256(buf)
	return sum[:16]
}

// usageReader reads what the requests of a transcript's usage items used,
// in order: from the cache a window at a time, or as indexed since.
type usageReader struct {
	x        *index
	from, to int
	got      map[int]Usage
}

func (r *usageReader) at(item int) (Usage, bool, error) {
	if item >= r.x.saved {
		u, ok := r.x.usage[item]
		return u, ok, nil
	}
	if item < r.from || item >= r.to {
		got, err := r.x.cache.Usage(r.x.key, item, min(item+usageWindow, r.x.saved))
		if err != nil {
			return Usage{}, false, err
		}
		r.from, r.to, r.got = item, min(item+usageWindow, r.x.saved), got
	}
	u, ok := r.got[item]
	return u, ok, nil
}
