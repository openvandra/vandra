package agentplugin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// readLines and readBytes bound the lines of one read call, or of one
	// chunk of a stream: a page read of another transcript passes on the
	// pipe between a long transcript's chunks.
	readLines = 2048
	readBytes = 4 << 20
	// maxRead bounds what a read call answers, in protobuf's binary form:
	// in base64 it stays well inside maxLine.
	maxRead = 16 << 20
)

// ReadLines reads r's lines with the plugin, which reads them from the
// file itself. What it answers is checked to lie within r.
func (p *Plugin) ReadLines(r app.LineRange, project bool, m app.Meter) ([]app.LineRead, error) {
	lines := min(cmp.Or(r.Lines, readLines), readLines)
	in := &apppb.PluginRead{
		Source:  &apppb.PluginRead_Range{Range: &apppb.PluginRange{Path: r.Path, From: r.From, To: r.To, MaxLines: uint32(lines), MaxBytes: readBytes}},
		Project: project,
		Images:  r.Images,
	}
	got, err := p.read(in, m)
	if err != nil {
		return nil, err
	}
	if _, err := within(got, lines, r.To-r.From); err != nil {
		return nil, err
	}
	return got, nil
}

// StreamLines reads r's lines with the plugin a chunk at a time, as
// ReadLines would read them one call after another, while the plugin
// reads on ahead within the stream's window. What it streams is checked to
// lie within r, each chunk from where the one before ended.
func (p *Plugin) StreamLines(ctx context.Context, r app.LineRange, project bool, m app.Meter, each func([]app.LineRead) error) error {
	c, err := p.conn(ctx)
	if err != nil {
		return err
	}
	lines := min(cmp.Or(r.Lines, readLines), readLines)
	in := &apppb.PluginStream{
		Range:   &apppb.PluginRange{Path: r.Path, From: r.From, To: r.To, MaxLines: uint32(lines), MaxBytes: readBytes},
		Project: project,
		Images:  r.Images,
		Window:  maxWindow,
	}
	pm, _ := m.(*meter)
	if pm != nil {
		in.Meter = &apppb.PluginMeterState{State: pm.state, ForCompaction: pm.forCompaction}
	}
	span := r.To - r.From
	return c.stream(ctx, "stream", in, maxWindow, callTimeout, func(ch *apppb.PluginChunk) error {
		got, err := linesIn(ch.GetRead(), in.GetProject() && slices.Contains(p.about().GetCapabilities(), capTitles))
		if err != nil {
			return err
		}
		n, err := within(got, lines, span)
		if err != nil {
			return err
		}
		span -= n
		if pm != nil {
			pm.state = ch.GetState()
		}
		return each(got)
	})
}

// readLine reads one line given, as Project and a meter's Line do.
func (p *Plugin) readLine(line []byte, project bool, m app.Meter) (app.LineRead, error) {
	in := &apppb.PluginRead{Source: &apppb.PluginRead_Lines{Lines: &apppb.PluginLines{Lines: [][]byte{line}}}, Project: project}
	got, err := p.read(in, m)
	if err != nil {
		return app.LineRead{}, err
	}
	if len(got) != 1 {
		return app.LineRead{}, fmt.Errorf("agentplugin: read %d lines of 1", len(got))
	}
	return got[0], nil
}

// read calls read, metering on from m where m is the plugin's own meter,
// and moves m on as the plugin says.
func (p *Plugin) read(in *apppb.PluginRead, m app.Meter) ([]app.LineRead, error) {
	pm, _ := m.(*meter)
	if pm != nil {
		in.Meter = &apppb.PluginMeterState{State: pm.state, ForCompaction: pm.forCompaction}
	}
	var res apppb.PluginReadResult
	if err := p.quick("read", in, &res); err != nil {
		return nil, err
	}
	out, err := linesIn(res.GetRead(), in.GetProject() && slices.Contains(p.about().GetCapabilities(), capTitles))
	if err != nil {
		return nil, err
	}
	if pm != nil {
		pm.state = res.GetState()
	}
	return out, nil
}

// linesIn is the lines a read answered, a PluginLinesRead in binary.
func linesIn(b []byte, titles bool) ([]app.LineRead, error) {
	var read apppb.PluginLinesRead
	if err := proto.Unmarshal(b, &read); err != nil {
		return nil, err
	}
	out := make([]app.LineRead, len(read.GetLines()))
	for i, l := range read.GetLines() {
		out[i] = app.LineRead{Size: l.GetSize(), Items: l.GetItems()}
		if titles {
			out[i].Title = app.TranscriptTitle(l.GetTitle())
		}
		for _, u := range l.GetUsage() {
			out[i].Used = append(out[i].Used, usageIn(u))
		}
	}
	return out, nil
}

// within checks that got, at most lines of them, lie within span bytes,
// and returns the bytes they take.
func within(got []app.LineRead, lines int, span int64) (int64, error) {
	if len(got) > lines {
		return 0, fmt.Errorf("agentplugin: read %d lines of at most %d", len(got), lines)
	}
	var n int64
	for _, l := range got {
		if l.Size <= 0 || l.Size > span-n {
			return 0, errors.New("agentplugin: read lines beyond the range asked")
		}
		n += l.Size
	}
	return n, nil
}

// read answers a read call: the lines projected over the processors, as
// the Node would project them itself, and metered in order meanwhile.
func read(a app.Agent, in *apppb.PluginRead) (*apppb.PluginReadResult, error) {
	var lines [][]byte
	var sizes []int64
	switch src := in.GetSource().(type) {
	case *apppb.PluginRead_Range:
		var err error
		if lines, sizes, err = readRange(src.Range); err != nil {
			return nil, err
		}
	case *apppb.PluginRead_Lines:
		lines = src.Lines.GetLines()
		for _, l := range lines {
			sizes = append(sizes, int64(len(l))+1)
		}
	default:
		return nil, invalid(errors.New("no lines to read"))
	}
	res, _, err := projectRead(a, in, lines, sizes)
	return res, err
}

// readRange reads the lines of r, within the bounds of a read.
func readRange(r *apppb.PluginRange) ([][]byte, []int64, error) {
	return app.ReadRange(r.GetPath(), r.GetFrom(), r.GetTo(), int(min(r.GetMaxLines(), readLines)), min(r.GetMaxBytes(), readBytes))
}

// stream answers a stream call: the lines of its range read as reads one
// after another would read them. The lines of the chunks ahead are read
// from the file and projected while the chunk before is sent, as many as
// the window lets the Node hold: projected one at a time, a chunk would
// wait on its longest line.
func stream(ctx context.Context, c *conn, a app.Agent, in *apppb.PluginStream) error {
	r := in.GetRange()
	if r == nil {
		return invalid(errors.New("no range to stream"))
	}
	ctx, stop := context.WithCancel(ctx)
	// The producer may be blocked on a full window when credit expires.
	// Release it and join all projections before returning the service slot.
	var workers sync.WaitGroup
	defer func() {
		stop()
		workers.Wait()
	}()
	read := &apppb.PluginRead{Project: in.GetProject(), Meter: in.GetMeter(), Images: in.GetImages()}
	// Projecting ahead asks only whether to meter, while sending moves
	// read's meter state on: it keeps a request of its own.
	project := &apppb.PluginRead{Project: read.Project, Meter: read.Meter, Images: read.Images}
	ahead := make(chan *projecting, min(max(in.GetWindow(), 1), maxWindow))
	workers.Go(func() {
		defer close(ahead)
		for from := r.GetFrom(); ctx.Err() == nil; {
			lines, sizes, err := readRange(&apppb.PluginRange{Path: r.GetPath(), From: from, To: r.GetTo(), MaxLines: r.GetMaxLines(), MaxBytes: r.GetMaxBytes()})
			p := &projecting{lines: lines, err: err, done: make(chan struct{})}
			if err == nil {
				workers.Go(func() {
					defer close(p.done)
					p.read = projectLines(a, project, lines, sizes)
				})
			} else {
				close(p.done)
			}
			select {
			case ahead <- p:
			case <-ctx.Done():
				return
			}
			if err != nil || len(lines) == 0 {
				return
			}
			for _, n := range sizes {
				from += n
			}
		}
	})
	// left holds lines projected and not yet sent: those that did not fit
	// in a chunk start the next.
	var left *projecting
	return c.send(ctx, in.GetWindow(), func() (*apppb.PluginChunk, error) {
		if left == nil || len(left.lines) == 0 {
			var ok bool
			if left, ok = <-ahead; !ok {
				return nil, context.Cause(ctx)
			}
			<-left.done
			if left.err != nil || len(left.lines) == 0 {
				return nil, left.err
			}
		}
		res, kept, err := finishRead(a, read, left.lines, left.read)
		if err != nil {
			return nil, err
		}
		left.lines, left.read = left.lines[kept:], left.read[kept:]
		if read.Meter != nil {
			read.Meter = &apppb.PluginMeterState{State: res.GetState(), ForCompaction: read.Meter.ForCompaction}
		}
		return &apppb.PluginChunk{Read: res.GetRead(), State: res.GetState()}, nil
	})
}

// projecting is a chunk's lines being projected, until done.
type projecting struct {
	lines [][]byte
	read  []*apppb.PluginLineRead
	err   error
	done  chan struct{}
}

// projectRead projects and meters lines read, of sizes, as in asks.
// It answers how many of them it read, the first: those that fit.
func projectRead(a app.Agent, in *apppb.PluginRead, lines [][]byte, sizes []int64) (*apppb.PluginReadResult, int, error) {
	return finishRead(a, in, lines, projectLines(a, in, lines, sizes))
}

// projectLines projects lines read, of sizes, as in asks, spread over the
// processors; a linewise agent's are metered so too.
func projectLines(a app.Agent, in *apppb.PluginRead, lines [][]byte, sizes []int64) []*apppb.PluginLineRead {
	read := make([]*apppb.PluginLineRead, len(lines))
	for i := range read {
		read[i] = &apppb.PluginLineRead{Size: sizes[i]}
	}
	lw, apart := a.(app.Linewise)
	apart = apart && in.GetMeter() != nil
	if !in.GetProject() && !apart {
		return read
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(lines)) {
		wg.Go(func() {
			for i := next.Add(1) - 1; i < int64(len(lines)); i = next.Add(1) - 1 {
				// A line too long, or that the agent cannot read, has no
				// items.
				if lines[i] == nil {
					continue
				}
				if apart {
					read[i].Usage = meterLine(readMeter(lw, in.GetMeter()), lines[i])
				}
				if !in.GetProject() {
					continue
				}
				if t, ok := a.(app.Titled); ok {
					read[i].Title = app.TranscriptTitle(t.LineTitle(lines[i]))
				}
				if items, err := a.Project(lines[i]); err == nil {
					if !in.GetImages() {
						app.DescribeImages(items)
					}
					read[i].Items = items
				}
			}
		})
	}
	wg.Wait()
	return read
}

func readMeter(m app.Metered, st *apppb.PluginMeterState) app.Meter {
	if st.ForCompaction {
		return app.CompactionMeter(m)
	}
	return m.Meter()
}

// finishRead meters in order the lines projected into read, unless the
// agent is linewise, and answers those of them that fit, the first.
func finishRead(a app.Agent, in *apppb.PluginRead, lines [][]byte, read []*apppb.PluginLineRead) (*apppb.PluginReadResult, int, error) {
	var newMeter func() (app.Meter, error)
	if st := in.GetMeter(); st != nil {
		m, ok := a.(app.Metered)
		if !ok {
			return nil, 0, invalid(errors.New("the agent keeps no usage to meter"))
		}
		newMeter = func() (app.Meter, error) {
			meter := readMeter(m, st)
			if len(st.GetState()) == 0 {
				return meter, nil
			}
			if err := meter.Resume(st.GetState()); err != nil {
				return nil, invalid(err)
			}
			return meter, nil
		}
	}
	if _, linewise := a.(app.Linewise); linewise {
		newMeter = nil
	}
	kept := fit(read)
	var state []byte
	if newMeter != nil {
		var err error
		if state, err = meterRead(newMeter, lines[:kept], read[:kept]); err != nil {
			return nil, 0, err
		}
	}
	b, err := proto.Marshal(&apppb.PluginLinesRead{Lines: read[:kept]})
	if err != nil {
		return nil, 0, err
	}
	return &apppb.PluginReadResult{Read: b, State: state}, kept, nil
}

// meterRead meters lines in order into read with a new meter, and returns
// its state after them.
func meterRead(newMeter func() (app.Meter, error), lines [][]byte, read []*apppb.PluginLineRead) ([]byte, error) {
	meter, err := newMeter()
	if err != nil {
		return nil, err
	}
	for i, line := range lines {
		read[i].Usage = nil
		if line != nil {
			read[i].Usage = meterLine(meter, line)
		}
	}
	return meter.State(), nil
}

// meterLine is what meter reads line's requests used as.
func meterLine(meter app.Meter, line []byte) []*apppb.PluginUsage {
	var out []*apppb.PluginUsage
	for _, u := range meter.Line(line) {
		out = append(out, usageOut(u))
	}
	return out
}

// fit returns how many of read fit in an answer of maxRead bytes, at least
// one: a line whose items alone do not fit has each reduced to its id.
func fit(read []*apppb.PluginLineRead) int {
	total := 0
	for i, l := range read {
		n := proto.Size(l)
		if n > maxRead {
			for k, it := range l.Items {
				l.Items[k] = &apppb.Item{Id: it.GetId()}
			}
			n = proto.Size(l)
		}
		if i > 0 && total+n > maxRead {
			return i
		}
		total += n
	}
	return len(read)
}
