package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// A transcript first opened with much to read is shown from its end at
// once, and indexed whole behind. Its log's offsets then count from the
// cut, the start of a line near the end of the agent's file where the
// tail begins: the tail's items take the offsets from cutOffset, the bytes
// of the transcript's files before the cut, and the items before the cut
// the offsets just below it, as a line yields no more items than it has
// bytes. So the tail's offsets hold once the whole is indexed, under the
// same epoch, and the log's start is known, and moves down to it, once
// the index reaches the cut.
//
// Until the index has read up to the tail's end, the tail serves what the
// index has not read; the turn scan, usage and the Node's own reads wait
// for the whole.

const (
	// tailFirst is how many bytes a transcript has to read, first
	// opened, before it is shown from its tail.
	tailFirst = 16 << 20
	// tailItems is how many items a tail is read back for, as many as a
	// client first shows: back from the end tailWindow bytes, then four
	// times as many each time, up to tailBytes.
	tailItems  = 400
	tailWindow = 1 << 20
	tailBytes  = 64 << 20
)

// errRestarted stops indexing behind a tail once the index starts again.
var errRestarted = errors.New("app: the transcript's index started again")

// tail is what is indexed of the end of a transcript's agent file, from
// the cut: where each line starts and the offset in the tail of its first
// item, what its usage items' requests used, and its last user message.
type tail struct {
	end      int64
	starts   []int64
	firsts   []int
	items    int
	meter    Meter
	usage    map[int]Usage
	lastUser int
	anyUser  bool
	// turn is the first line that starts a user's turn, or -1.
	turn int
}

// cutOffset is the offset of the first item of the tail: the bytes of the
// transcript's files before the cut.
func (x *index) cutOffset() uint64 {
	n := uint64(x.cut)
	for _, s := range x.segs[:len(x.segs)-1] {
		n += uint64(max(s.limit, 0))
	}
	return n
}

// start is the log's first offset, as far as is known: where reading
// back has got to, until the index finds it; head the next to come.
func (x *index) start() uint64 {
	switch {
	case x.based:
		return x.base
	case x.back != nil:
		return x.backStart()
	}
	return x.cutOffset()
}

func (x *index) head() uint64 {
	switch {
	case x.tail != nil:
		return x.cutOffset() + uint64(x.tail.items)
	case !x.based:
		return x.cutOffset()
	}
	return x.base + uint64(x.items)
}

// reachCut takes the log's start once the index of segment i stands at
// the cut, or at a line reading back marked. Should the two not agree,
// catching up finds the index differs from its tail.
func (x *index) reachCut(i int) {
	if !x.tailed || x.based {
		return
	}
	switch pos := x.segs[i].size; {
	case i == len(x.segs)-1 && pos == x.cut:
		x.base, x.based = x.cutOffset()-uint64(x.items), true
	case x.back != nil:
		if m, ok := x.back.at(i, pos); ok {
			_ = x.met(m)
		}
	}
}

// beginTail shows the transcript from the end of its agent's file, size
// bytes, at once, and starts indexing it whole behind: from the cut kept,
// if tailed, or one found near the end. It reports false where there is no
// tail to show, as when the end is one unfinished line.
func (x *index) beginTail(size int64) (bool, error) {
	last := len(x.segs) - 1
	path := x.segs[last].path
	var t *tail
	var err error
	if x.tailed {
		t, err = readTail(x.agent, path, x.cut, size)
	} else {
		var cut int64
		if cut, t, err = findTail(x.agent, path, size); err == nil && t.items > 0 {
			first, _, err := ReadRange(path, cut, size, 1, 1)
			if err != nil || len(first) == 0 {
				return false, err
			}
			// The cut names the epoch, so offsets counted from another cut
			// never pass for these.
			var prev []byte
			if x.chained {
				prev = x.epoch
			}
			x.epoch = epochOf(x.desc, first[0], fmt.Appendf(prev, "\x00tail %d", cut))
			x.begun, x.tailed, x.cut, x.based, x.dirty = true, true, cut, false, true
		}
	}
	if err != nil || t.items == 0 {
		return false, err
	}
	x.tail = t
	if err := x.newBack(); err != nil {
		return false, err
	}
	x.save()
	x.behind = nil
	x.indexBehind()
	return true, nil
}

// regrow shows the transcript from the end of its agent's file, size
// bytes, at once, where it grew far past what the index had read, as while
// the Node was not running, and indexes the rest behind, as beginTail
// does: from a cut found near the end, under an epoch of its own, as the
// items in between are yet to be counted. What the index had read it
// keeps, its items in order from the first: they stand, under the new
// epoch, as far further on as the start, once known, says. It reports
// false where there is no tail to show past what the index had read.
func (x *index) regrow(size int64) (bool, error) {
	last := len(x.segs) - 1
	path := x.segs[last].path
	cut, t, err := findTail(x.agent, path, size)
	if err != nil || t.items == 0 || cut < x.segs[last].size {
		return false, err
	}
	first, _, err := ReadRange(path, cut, size, 1, 1)
	if err != nil || len(first) == 0 {
		return false, err
	}
	x.prev, x.prevBase = x.epoch, x.base
	x.epoch = epochOf(x.desc, first[0], fmt.Appendf(slices.Clone(x.epoch), "\x00tail %d", cut))
	x.tailed, x.cut, x.based, x.dirty = true, cut, false, true
	x.tail = t
	if err := x.newBack(); err != nil {
		return false, err
	}
	x.save()
	x.behind = nil
	x.indexBehind()
	return true, nil
}

// indexBehind starts indexing the transcript whole behind its tail.
func (x *index) indexBehind() {
	x.caught, x.indexing = make(chan struct{}), true
	var total int64
	for _, s := range x.segs[:len(x.segs)-1] {
		total += max(s.limit, 0)
	}
	total += x.tail.end
	x.reading.Store(&loadProgress{since: time.Now(), read: x.indexed(), total: total})
	if x.started != nil {
		x.started()
	}
	go x.catchUp(x.gen)
}

// catchUp indexes the transcript whole up to its tail's end, as the tail
// grows meanwhile, then lets the tail go.
func (x *index) catchUp(gen int) {
	begun := time.Now()
	err := x.readBehind(gen)
	defer x.lock("caught up")()
	if x.gen != gen {
		return
	}
	x.reading.Store(nil)
	x.indexing = false
	close(x.caught)
	if err != nil {
		x.behind = err
		slog.Warn("a transcript was not indexed behind its tail", "file", filepath.Base(x.growing()), "error", err)
		return
	}
	if want := x.cutOffset() + uint64(x.tail.items); x.base+uint64(x.items) != want {
		// The whole holds other items than the tail: shown afresh.
		slog.Warn("a transcript's index differs from its tail", "file", filepath.Base(x.growing()), "items", x.base+uint64(x.items), "tail", want)
		x.rewritten()
		return
	}
	x.tail, x.back = nil, nil
	x.save()
	x.takeTasks()
	if x.isReady() && x.ready != nil {
		x.ready()
	}
	slog.Info("a transcript was indexed behind its tail", "file", filepath.Base(x.growing()), "took", time.Since(begun).Round(time.Millisecond))
}

// readBehind indexes each segment in turn, the agent's file up to where
// the tail ends, again as long as the tail has grown.
func (x *index) readBehind(gen int) error {
	last := len(x.segs) - 1
	for i := range x.segs {
		for {
			unlock := x.lock("index behind")
			if x.gen != gen {
				unlock()
				return errRestarted
			}
			to := int64(-1)
			if i == last {
				if x.segs[i].size >= x.tail.end {
					unlock()
					return nil
				}
				to = x.tail.end
			}
			unlock()
			done, err := x.refreshSeg(context.Background(), i, to, gen)
			if err != nil || !done {
				return err
			}
			if i < last {
				break
			}
		}
	}
	return nil
}

// refreshTail indexes what the agent's file has had appended since the
// tail was last read, while the index reads behind, and starts the index
// reading behind again if it stopped.
func (x *index) refreshTail(ctx context.Context) error {
	path := x.growing()
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if st.Size() < x.tail.end {
		x.rewritten()
		return x.refresh(ctx)
	}
	if !x.indexing {
		x.indexBehind()
	}
	t := x.tail
	err = streamRange(ctx, x.agent, LineRange{Path: path, From: t.end, To: st.Size()}, true, t.meter, func(got []LineRead) error {
		for _, line := range got {
			items := shown(line.Items, nil)
			for _, it := range items {
				if len(x.fresh) == maxFresh {
					x.fresh = append(x.fresh[:0], x.fresh[maxFresh/2:]...)
				}
				x.fresh = append(x.fresh, it.GetId())
			}
			t.add(line.Size, items, line.Used)
		}
		return nil
	})
	return err
}

// findTail finds the cut near the end of the file at path, size bytes:
// the start of a line far enough back for tailItems items, at a line that
// starts a user's turn where one does, so a client shows a turn whole.
func findTail(agent Agent, path string, size int64) (int64, *tail, error) {
	for w := int64(tailWindow); ; w *= 4 {
		from, err := lineAfter(path, max(size-w, 0), size)
		if err != nil {
			return 0, nil, err
		}
		t, err := readTail(agent, path, from, size)
		if err != nil {
			return 0, nil, err
		}
		enough := t.turn >= 0 && t.items-t.firsts[t.turn] >= tailItems
		if !enough && from > 0 && w < tailBytes {
			continue
		}
		if t.turn <= 0 || from == 0 {
			return from, t, nil
		}
		cut := t.starts[t.turn]
		t, err = readTail(agent, path, cut, size)
		return cut, t, err
	}
}

// lineAfter is where the first line starting at or after byte at of the
// file at path begins, within size bytes; size if none does.
func lineAfter(path string, at, size int64) (int64, error) {
	if at == 0 {
		return 0, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(io.NewSectionReader(f, at-1, size-at+1), readBuffer)
	n := at - 1
	for {
		chunk, err := r.ReadSlice('\n')
		n += int64(len(chunk))
		switch {
		case err == nil:
			return n, nil
		case errors.Is(err, io.EOF):
			return size, nil
		case !errors.Is(err, bufio.ErrBufferFull):
			return 0, err
		}
	}
}

// readTail reads the whole lines of the file at path from byte from up to
// byte to as a tail.
func readTail(agent Agent, path string, from, to int64) (*tail, error) {
	t := &tail{end: from, usage: map[int]Usage{}, turn: -1}
	if m, ok := as[Metered](agent); ok {
		t.meter = m.Meter()
	}
	err := streamRange(context.Background(), agent, LineRange{Path: path, From: from, To: to}, true, t.meter, func(got []LineRead) error {
		for _, line := range got {
			t.add(line.Size, shown(line.Items, nil), line.Used)
		}
		return nil
	})
	return t, err
}

// add takes the next line, size bytes, its items and what its requests
// used.
func (t *tail) add(size int64, items []*apppb.Item, used []Usage) {
	if u := firstUser(items); u && t.turn < 0 {
		t.turn = len(t.starts)
	}
	t.starts, t.firsts = append(t.starts, t.end), append(t.firsts, t.items)
	for _, it := range items {
		if it.GetUsage() != nil {
			for _, u := range used {
				if "usage:"+u.ID == it.GetId() {
					t.usage[t.items] = u
				}
			}
		}
		if u := it.GetUser(); u != nil && u.GetAttachedTo() == "" {
			t.lastUser, t.anyUser = t.items, true
		}
		t.items++
	}
	t.end += size
}

// firstUser says whether items start with a user's message.
func firstUser(items []*apppb.Item) bool {
	return len(items) > 0 && items[0].GetUser() != nil && items[0].GetUser().GetAttachedTo() == ""
}

// line is the tail's line holding its item k.
func (t *tail) line(k int) int {
	return sort.Search(len(t.firsts), func(i int) bool { return t.firsts[i] > k }) - 1
}
