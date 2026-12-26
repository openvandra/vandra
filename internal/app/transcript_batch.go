package app

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// batchBytes and batchLines bound the lines read here together; a
	// batch holds at least one line, which may run to maxLine.
	batchBytes = 16 << 20
	batchLines = 1024
)

// ReadRange reads the whole lines of the file at path from byte from up to
// byte to, as transcripts are indexed: at most maxLines of them, ending
// once maxBytes are read. A line longer than 64 MiB comes back nil; one
// unfinished at to is left out. sizes are the bytes each took, newline
// included.
func ReadRange(path string, from, to int64, maxLines int, maxBytes int64) (lines [][]byte, sizes []int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(io.NewSectionReader(f, from, max(to-from, 0)), readBuffer)
	var held int64
	for len(lines) < maxLines && held < maxBytes {
		line, n, err := readLine(r)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		lines, sizes = append(lines, line), append(sizes, n)
		held += n
	}
	return lines, sizes, nil
}

// readRange reads r's lines with agent: by the agent where it is Batching;
// else here, the lines projected spread over the processors, as a large
// transcript is indexed whole when first opened and a line at a time kept
// the opening waiting on a single core, and metered meanwhile. None are
// read where r holds no whole line.
func readRange(agent Agent, r LineRange, project bool, m Meter) ([]LineRead, error) {
	if b, ok := as[Batching](agent); ok {
		got, err := b.ReadLines(r, project, m)
		return capItems(got), err
	}
	lines, sizes, err := ReadRange(r.Path, r.From, r.To, min(cmp.Or(r.Lines, batchLines), batchLines), batchBytes)
	if err != nil {
		return nil, err
	}
	projected := make(chan [][]*apppb.Item, 1)
	go func() {
		if project {
			projected <- projectLines(agent, lines)
			return
		}
		projected <- make([][]*apppb.Item, len(lines))
	}()
	used := meterLines(m, lines)
	out := make([]LineRead, len(lines))
	for i, items := range <-projected {
		out[i] = LineRead{Size: sizes[i], Items: items, Used: used[i]}
	}
	if t, ok := as[Titled](agent); ok && project {
		for i, l := range lines {
			if l != nil {
				out[i].Title = TranscriptTitle(t.LineTitle(l))
			}
		}
	}
	return capItems(out), nil
}

// capItems keeps of each line's items as many as it has bytes: a log
// shown from its tail counts its offsets on that.
func capItems(got []LineRead) []LineRead {
	for i := range got {
		if int64(len(got[i].Items)) > got[i].Size {
			got[i].Items = got[i].Items[:got[i].Size]
		}
	}
	return got
}

// streamRange reads all of r's whole lines with agent, as readRange does
// one call after another, giving each to each a few at a time: streamed by
// the agent where it is Batching. An error each returns stops it.
func streamRange(ctx context.Context, agent Agent, r LineRange, project bool, m Meter, each func([]LineRead) error) error {
	if b, ok := as[Batching](agent); ok {
		return b.StreamLines(ctx, r, project, m, func(got []LineRead) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return each(capItems(got))
		})
	}
	for r.From < r.To {
		if err := ctx.Err(); err != nil {
			return err
		}
		got, err := readRange(agent, r, project, m)
		if err != nil || len(got) == 0 {
			return err
		}
		if err := each(got); err != nil {
			return err
		}
		for _, l := range got {
			r.From += l.Size
		}
	}
	return nil
}

// projectLines projects each line, none for one too long or that agent
// cannot read, spread over the processors.
func projectLines(agent Agent, lines [][]byte) [][]*apppb.Item {
	out := make([][]*apppb.Item, len(lines))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(lines)) {
		wg.Go(func() {
			for i := next.Add(1) - 1; i < int64(len(lines)); i = next.Add(1) - 1 {
				if lines[i] == nil {
					continue
				}
				if items, err := agent.Project(lines[i]); err == nil {
					out[i] = items
				}
			}
		})
	}
	wg.Wait()
	return out
}

// meterLines reads what each line's requests used, in order, as m keeps
// what earlier lines said.
func meterLines(m Meter, lines [][]byte) [][]Usage {
	used := make([][]Usage, len(lines))
	if m == nil {
		return used
	}
	for i, line := range lines {
		if line != nil {
			used[i] = m.Line(line)
		}
	}
	return used
}

// lineReads reads the indexed lines of a transcript from a mark on, a few
// at a time, moving from one segment's file to the next.
type lineReads struct {
	x   *index
	seg int
	pos int64
	// meter, if set, meters the lines read, as only a Linewise agent's
	// may be out of order.
	meter Meter
}

func (x *index) reads(from TranscriptMark) *lineReads {
	return &lineReads{x: x, seg: from.Seg, pos: from.Line}
}

// end is how far segment seg is read: the agent's file as far as its
// tail, while it has one, and a copied part to its last whole line while
// it is read back.
func (x *index) end(seg int) int64 {
	switch {
	case seg == len(x.segs)-1 && x.tail != nil:
		return x.tail.end
	case seg < len(x.segs)-1 && x.back != nil:
		return x.back.ends[seg]
	}
	return x.segs[seg].size
}

// next projects the next few lines, at least one; past the last indexed,
// it is io.ErrUnexpectedEOF.
func (l *lineReads) next() ([]LineRead, error) {
	for l.seg < len(l.x.segs) && l.pos >= l.x.end(l.seg) {
		l.seg, l.pos = l.seg+1, 0
	}
	if l.seg == len(l.x.segs) {
		return nil, io.ErrUnexpectedEOF
	}
	s := l.x.segs[l.seg]
	got, err := readRange(l.x.agent, LineRange{Path: s.path, From: l.pos, To: l.x.end(l.seg), Lines: chunkLines}, true, l.meter)
	if err != nil {
		return nil, err
	}
	if len(got) == 0 {
		// The file no longer holds what was indexed of it.
		return nil, io.ErrUnexpectedEOF
	}
	for _, r := range got {
		l.pos += r.Size
	}
	return got, nil
}
