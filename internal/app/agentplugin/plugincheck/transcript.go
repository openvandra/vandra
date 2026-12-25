package plugincheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxSingly bounds the lines also read one at a time.
const maxSingly = 50

// transcript has the plugin read the transcript of s each way a Node does,
// and returns its lines where all of them agree.
func (c *check) transcript(ctx context.Context, s app.SessionRef) ([]app.LineRead, bool) {
	t := c.p.Transcript(s)
	switch {
	case t.Unavailable:
		c.r.fail("transcript", `"transcript" was answered with an error`)
		return nil, false
	case !filepath.IsAbs(t.Path):
		c.r.fail("transcript", "the path %q is not absolute", t.Path)
		return nil, false
	}
	data, err := wholeLines(t.Path)
	if err != nil {
		c.r.fail("transcript", "after a turn: %v", err)
		return nil, false
	}
	c.r.ok("transcript", "%s, %d lines", t.Path, bytes.Count(data, []byte("\n")))

	read, err := readWhole(c.p, t.Path, int64(len(data)))
	if err == nil {
		err = readSingly(c.p, data, read)
	}
	if err != nil {
		c.r.fail("read", "%v", err)
		return nil, false
	}
	if !c.parts(ctx, t.Path, read, 1) {
		return nil, false
	}
	c.r.ok("read", "%d items, the same read again and in parts", len(itemsOf(read)))
	c.r.ok("stream", "the same as read")
	return read, true
}

// parts reads and streams parts of the file at path, whose lines are all,
// as a Node does: going on from the line numbered from, up to a byte within
// a line, and a line at a time.
func (c *check) parts(ctx context.Context, path string, all []app.LineRead, from int) bool {
	ends := make([]int64, len(all)+1)
	for i, l := range all {
		ends[i+1] = ends[i] + l.Size
	}
	n, singly := len(all), min(len(all), maxSingly)
	for _, part := range []struct {
		what string
		r    app.LineRange
		want []app.LineRead
	}{
		{"the whole", app.LineRange{To: ends[n]}, all},
		{"from a later line on", app.LineRange{From: ends[from], To: ends[n]}, all[from:]},
		{"up to the middle of a line", app.LineRange{To: ends[n-1] + all[n-1].Size/2}, all[:n-1]},
		{"a line at a time", app.LineRange{To: ends[singly], Lines: 1}, all[:singly]},
	} {
		if part.r.From == part.r.To {
			continue
		}
		part.r.Path = path
		got, err := readRange(c.p, part.r)
		if err == nil {
			err = same(part.want, got)
		}
		if err != nil {
			c.r.fail("read", "%s: %v", part.what, err)
			return false
		}
		if got, err = c.stream(ctx, part.r); err == nil {
			err = same(part.want, got)
		}
		if err != nil {
			c.r.fail("stream", "%s: %v", part.what, err)
			return false
		}
	}
	return true
}

func (c *check) stream(ctx context.Context, r app.LineRange) ([]app.LineRead, error) {
	ctx, stop := context.WithTimeout(ctx, c.o.Timeout)
	defer stop()
	var out []app.LineRead
	err := c.p.StreamLines(ctx, r, true, nil, func(l []app.LineRead) error {
		if len(l) == 0 {
			return errors.New("a chunk held no lines; end the stream once there are none left")
		}
		if len(out) == 0 && r.Lines == 1 {
			// Taken slowly, so that a chunk sent beyond the window is seen.
			time.Sleep(settle)
		}
		out = append(out, l...)
		return nil
	})
	return out, err
}

// wholeLines is what the file at path holds but for a line still being
// written.
func wholeLines(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	n := bytes.LastIndexByte(data, '\n') + 1
	if n == 0 {
		return nil, fmt.Errorf("%s holds no whole line", path)
	}
	return data[:n], nil
}

// readWhole reads the file at path, of size bytes in whole lines.
func readWhole(p *agentplugin.Plugin, path string, size int64) ([]app.LineRead, error) {
	out, err := readRange(p, app.LineRange{Path: path, To: size})
	if err != nil {
		return nil, err
	}
	at := int64(0)
	for _, l := range out {
		at += l.Size
	}
	if at < size {
		return nil, fmt.Errorf("no line was read at byte %d, where there is one", at)
	}
	return out, nil
}

// readRange reads r one call after another, until there is no line left.
func readRange(p *agentplugin.Plugin, r app.LineRange) ([]app.LineRead, error) {
	var out []app.LineRead
	for r.From < r.To {
		got, err := p.ReadLines(r, true, nil)
		if err != nil || len(got) == 0 {
			return out, err
		}
		for _, l := range got {
			r.From += l.Size
		}
		out = append(out, got...)
	}
	return out, nil
}

// readSingly checks each of the first lines given alone reads as it did
// from the file: that its size is its own, and that its items are the same
// each time and depend on no other line.
func readSingly(p *agentplugin.Plugin, data []byte, read []app.LineRead) error {
	at := int64(0)
	for i, l := range read {
		n := int64(bytes.IndexByte(data[at:], '\n') + 1)
		if l.Size != n {
			return fmt.Errorf("line %d takes %d bytes with its newline, and was read as %d", i+1, n, l.Size)
		}
		if i < maxSingly {
			items, err := p.Project(data[at : at+n-1])
			if err != nil {
				return fmt.Errorf("line %d given alone: %w", i+1, err)
			}
			if !slices.EqualFunc(items, l.Items, equal) {
				return fmt.Errorf("line %d given alone reads as other items than from the file: %v and %v", i+1, items, l.Items)
			}
		}
		at += n
	}
	return nil
}

// same says how got differs from the lines wanted.
func same(want, got []app.LineRead) error {
	if len(got) != len(want) {
		return fmt.Errorf("%d lines, where there are %d whole ones", len(got), len(want))
	}
	for i := range want {
		if got[i].Size != want[i].Size || !slices.EqualFunc(got[i].Items, want[i].Items, equal) {
			return fmt.Errorf("line %d of them is another than when the whole file was read", i+1)
		}
	}
	return nil
}

func equal(a, b *apppb.Item) bool { return proto.Equal(a, b) }

func itemsOf(lines []app.LineRead) []*apppb.Item {
	var out []*apppb.Item
	for _, l := range lines {
		out = append(out, l.Items...)
	}
	return out
}

// shown checks that items show the turn run on prompt.
func shown(items []*apppb.Item, prompt string, o *output, r *report) {
	ids := map[string]bool{}
	failed := r.failed
	asked, answered := false, false
	for _, it := range items {
		switch {
		case it.GetId() == "":
			r.fail("items", "one has no id: %v", it)
		case it.Kind == nil:
			r.fail("items", "%s is of no kind a Node knows", it.GetId())
		case ids[it.GetId()]:
			r.note("items", "%s is the id of more than one", it.GetId())
		}
		ids[it.GetId()] = true
		asked = asked || strings.Contains(it.GetUser().GetText(), prompt)
		answered = answered || it.GetAgent().GetText() != ""
	}
	if !asked {
		r.fail("items", "none is the message sent, %q", prompt)
	}
	if !answered {
		r.fail("items", "none is a reply of the agent's")
	}
	if r.failed == failed {
		r.ok("items", "the message and its reply are there")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for id := range o.live {
		if !ids[id] {
			r.note("live", "%q was shown live, and is under no such id in the transcript: the Node cannot tell it is the same", id)
		}
	}
}
