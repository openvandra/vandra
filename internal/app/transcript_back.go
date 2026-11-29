package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
)

// Until a transcript shown from its tail is indexed up to its cut, the
// items before the cut are read back from it as a read asks for them, a
// window of lines at a time. They take the offsets below the cut's, the
// item just before it cutOffset-1, as the index gives them once it
// reaches the cut: so a page read back is at its final offsets at once.
// The log's start is where reading back has got to, and moves down as it
// reads on, until the index finds the transcript's first item.
//
// What reading back learns is where lines start and how many items lie
// from each to the cut. The index, reading on from the start meanwhile,
// knows its first item's offset once it reaches a line reading back
// marked, or reading back reaches where the index stands.

const (
	// backWindow is how many bytes a read back takes at first, at least,
	// and maxBackWindow at most, doubling as it reads on.
	backWindow    = 1 << 20
	maxBackWindow = 16 << 20
)

// backReach is how many items before those read back a read may ask for
// and have read back: a client reads back a page or two at a time.
const backReach = 4096

// backRead bounds the bytes one read reads back: a read further back sees
// the log start above it, and reads on from there next time.
var backRead int64 = 128 << 20

// backMark is where a line starts that reading back has found: at byte
// pos of segment seg, after items from it to the cut.
type backMark struct {
	seg   int
	pos   int64
	after int
}

// back is what reading back has found: marks from the cut back, the
// first at the cut, each before the one before it; ends are where each
// copied part's whole lines end.
type back struct {
	marks []backMark
	ends  []int64
	// whole marks it read back to the transcript's first byte.
	whole bool
}

var errBackChanged = errors.New("app: the transcript changed under a read back")

// newBack starts reading back from x's cut.
func (x *index) newBack() error {
	b := &back{marks: []backMark{{seg: len(x.segs) - 1, pos: x.cut}}}
	for _, s := range x.segs[:len(x.segs)-1] {
		end, err := wholeEnd(s.path, s.limit)
		if err != nil {
			return err
		}
		b.ends = append(b.ends, end)
	}
	x.back = b
	return nil
}

// frontier is the earliest mark found.
func (b *back) frontier() backMark { return b.marks[len(b.marks)-1] }

// backStart is the offset of the first item read back.
func (x *index) backStart() uint64 {
	return x.cutOffset() - uint64(x.back.frontier().after)
}

// mark is the latest mark at or before the item at offset o, read back.
func (x *index) backMark(o uint64) backMark {
	after := int(x.cutOffset() - o)
	b := x.back
	return b.marks[sort.Search(len(b.marks), func(i int) bool { return b.marks[i].after >= after })]
}

// backAt is the mark at byte pos of segment seg, if reading back found
// one there.
func (b *back) at(seg int, pos int64) (backMark, bool) {
	i := sort.Search(len(b.marks), func(i int) bool {
		m := b.marks[i]
		return m.seg < seg || m.seg == seg && m.pos <= pos
	})
	if i < len(b.marks) && b.marks[i].seg == seg && b.marks[i].pos == pos {
		return b.marks[i], true
	}
	return backMark{}, false
}

// forward is where the index stands: the segment it reads and how far.
func (x *index) forward() (int, int64) {
	last := len(x.segs) - 1
	for i, s := range x.segs[:last] {
		if !s.full {
			return i, s.size
		}
	}
	return last, x.segs[last].size
}

// readBack reads back until the item at offset o is read, the
// transcript's first byte is, or where the index stands, reading at most
// limit bytes.
func (x *index) readBack(o uint64, limit int64) error {
	b := x.back
	w := int64(backWindow)
	for !b.whole && x.backStart() > o && limit > 0 {
		f := b.frontier()
		if fs, fp := x.forward(); fs == f.seg && fp == f.pos {
			return x.met(f)
		}
		if f.pos == 0 {
			if f.seg == 0 {
				b.whole = true
				return x.met(f)
			}
			b.marks = append(b.marks, backMark{seg: f.seg - 1, pos: b.ends[f.seg-1], after: f.after})
			continue
		}
		n, err := x.readBackWindow(f, w)
		if err != nil {
			return err
		}
		limit, w = limit-n, min(2*w, maxBackWindow)
	}
	return nil
}

// readBackWindow reads the lines of the w bytes before mark f, or of the
// line holding them, back to where the index stands at most, and marks
// where they start. It returns the bytes it read.
func (x *index) readBackWindow(f backMark, w int64) (int64, error) {
	path := x.segs[f.seg].path
	fs, fp := x.forward()
	var from int64
	for ; ; w *= 4 {
		var err error
		if from, err = lineAfter(path, max(f.pos-w, 0), f.pos); err != nil {
			return 0, err
		}
		if from < f.pos || f.pos-w <= 0 {
			break
		}
	}
	if fs == f.seg && from <= fp {
		from = fp
	}
	var sizes []int64
	var counts []int
	err := streamRange(context.Background(), x.agent, LineRange{Path: path, From: from, To: f.pos}, true, nil, func(got []LineRead) error {
		for _, l := range got {
			sizes, counts = append(sizes, l.Size), append(counts, len(l.Items))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	at, after, items, bytes := f.pos, f.after, 0, int64(0)
	for k := len(sizes) - 1; k >= 0; k-- {
		at, after = at-sizes[k], after+counts[k]
		items, bytes = items+counts[k], bytes+sizes[k]
		if k == 0 || items >= markItems || bytes >= markBytes {
			x.back.marks = append(x.back.marks, backMark{seg: f.seg, pos: at, after: after})
			items, bytes = 0, 0
		}
	}
	if at != from {
		// The lines no longer end where the window does.
		return 0, errBackChanged
	}
	if fs == f.seg && from == fp {
		return f.pos - from, x.met(x.back.frontier())
	}
	return f.pos - from, nil
}

// met takes the log's start where the index stands at mark m: the items
// the index holds lie just before it.
func (x *index) met(m backMark) error {
	c := x.cutOffset()
	if uint64(m.after+x.items) > c {
		return fmt.Errorf("app: %d items read back and %d indexed, before an offset of %d", m.after, x.items, c)
	}
	base := c - uint64(m.after+x.items)
	if x.based && base != x.base {
		return fmt.Errorf("app: the transcript's items read back start at %d, not %d", base, x.base)
	}
	x.base, x.based = base, true
	return nil
}

// wholeEnd is where the whole lines of the first limit bytes of the file
// at path end, as far as it holds them; 0 if it holds none.
func wholeEnd(path string, limit int64) (int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	end := min(st.Size(), limit)
	buf := make([]byte, 64<<10)
	for end > 0 {
		n := min(int64(len(buf)), end)
		if _, err := f.ReadAt(buf[:n], end-n); err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		for i := n - 1; i >= 0; i-- {
			if buf[i] == '\n' {
				return end - n + i + 1, nil
			}
		}
		end -= n
	}
	return 0, nil
}
