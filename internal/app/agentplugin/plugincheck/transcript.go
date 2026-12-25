package plugincheck

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/agentplugin"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxSingly bounds the lines also read one at a time.
const maxSingly = 50

// transcript has the plugin read the transcript of s each way a Node does,
// and returns its items where all of them agree.
func transcript(ctx context.Context, p *agentplugin.Plugin, s app.SessionRef, r *report) ([]*apppb.Item, bool) {
	t := p.Transcript(s)
	switch {
	case t.Unavailable:
		r.fail("transcript", `"transcript" was answered with an error`)
		return nil, false
	case !filepath.IsAbs(t.Path):
		r.fail("transcript", "the path %q is not absolute", t.Path)
		return nil, false
	}
	data, err := wholeLines(t.Path)
	if err != nil {
		r.fail("transcript", "after a turn: %v", err)
		return nil, false
	}
	whole := int64(len(data))
	r.ok("transcript", "%s, %d lines", t.Path, bytes.Count(data, []byte("\n")))

	read, err := readAll(p, t.Path, whole)
	if err != nil {
		r.fail("read", "%v", err)
		return nil, false
	}
	if err := readSingly(p, data, read); err != nil {
		r.fail("read", "%v", err)
		return nil, false
	}
	items := itemsOf(read)
	r.ok("read", "%d items, the same read again", len(items))

	var streamed []app.LineRead
	err = p.StreamLines(ctx, app.LineRange{Path: t.Path, To: whole}, true, nil, func(l []app.LineRead) error {
		streamed = append(streamed, l...)
		return nil
	})
	if err == nil {
		err = same(read, streamed)
	}
	if err != nil {
		r.fail("stream", "%v", err)
		return nil, false
	}
	r.ok("stream", "the same as read")
	return items, true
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

func readAll(p *agentplugin.Plugin, path string, to int64) ([]app.LineRead, error) {
	var out []app.LineRead
	for from := int64(0); from < to; {
		got, err := p.ReadLines(app.LineRange{Path: path, From: from, To: to}, true, nil)
		if err != nil {
			return nil, err
		}
		if len(got) == 0 {
			return nil, fmt.Errorf("no line was read at byte %d, where there is one", from)
		}
		for _, l := range got {
			from += l.Size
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

func same(a, b []app.LineRead) error {
	if len(a) != len(b) {
		return fmt.Errorf("streamed %d lines, read %d", len(b), len(a))
	}
	for i := range a {
		if a[i].Size != b[i].Size || !slices.EqualFunc(a[i].Items, b[i].Items, equal) {
			return fmt.Errorf("line %d was streamed as other than read", i+1)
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
