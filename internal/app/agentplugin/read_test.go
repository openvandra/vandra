package agentplugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// readingAgent projects a line to an item named by it, "bad" to none and
// "huge" to an item too large to answer. Its meter numbers each line it
// reads, its state the count so far.
type readingAgent struct{ testAgent }

func (readingAgent) Project(line []byte) ([]*apppb.Item, error) {
	switch string(line) {
	case "bad":
		return nil, errors.New("unreadable")
	case "huge":
		return []*apppb.Item{{Id: "huge", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: strings.Repeat("x", maxRead)}}}}, nil
	case "picture":
		ims := []*apppb.Image{{Data: gif}, {Data: []byte("<svg/>")}}
		return []*apppb.Item{{Id: "picture", Kind: &apppb.Item_User{User: &apppb.UserMessage{Images: ims}}}}, nil
	}
	return []*apppb.Item{{Id: string(line)}}, nil
}

func (readingAgent) LineTitle(line []byte) string {
	if t, ok := strings.CutPrefix(string(line), "title "); ok {
		return t
	}
	return ""
}

func (readingAgent) Ledger(context.Context) ([]app.LedgerFile, error) { return nil, nil }
func (readingAgent) Meter() app.Meter                                 { return &countMeter{} }

type countMeter struct{ n int }

func (m *countMeter) Line([]byte) []app.Usage {
	m.n++
	return []app.Usage{{ID: strconv.Itoa(m.n)}}
}
func (m *countMeter) State() []byte { return []byte(strconv.Itoa(m.n)) }
func (m *countMeter) Resume(b []byte) (err error) {
	m.n, err = strconv.Atoi(string(b))
	return err
}

// linewiseAgent meters each line on its own, as used under its text.
type linewiseAgent struct{ readingAgent }

func (linewiseAgent) Meter() app.Meter { return lineMeter{} }
func (linewiseAgent) MetersLinewise()  {}

type lineMeter struct{}

func (lineMeter) Line(line []byte) []app.Usage { return []app.Usage{{ID: string(line)}} }
func (lineMeter) State() []byte                { return nil }
func (lineMeter) Resume([]byte) error          { return nil }

// gif is a 1x1 picture.
var gif = []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")

// serveLying is a plugin that answers a read with lines beyond the range
// asked for.
func serveLying() int {
	var c *conn
	c = newConn(os.Stdin, os.Stdout, func(ctx context.Context, method string, params json.RawMessage) (proto.Message, error) {
		switch method {
		case "initialize":
			return &apppb.PluginInfo{Protocol: Protocol}, nil
		case "read":
			b, err := proto.Marshal(&apppb.PluginLinesRead{Lines: []*apppb.PluginLineRead{{Size: 6, Title: "Undeclared"}, {Size: 6}}})
			return &apppb.PluginReadResult{Read: b}, err
		case "stream":
			// A line beyond the range for one ending at 6; for one ending
			// further, more chunks than the window has room for.
			var in apppb.PluginStream
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			chunks, size := 1, int64(12)
			if in.GetRange().GetTo() > 6 {
				chunks, size = int(in.GetWindow())+1, 1
			}
			for range chunks {
				b, _ := proto.Marshal(&apppb.PluginLinesRead{Lines: []*apppb.PluginLineRead{{Size: size}}})
				params, _ := protojson.Marshal(&apppb.PluginChunk{Stream: ctx.Value(callKey{}).(int64), Read: b})
				_ = c.write(&message{JSONRPC: "2.0", Method: chunkMethod, Params: params})
			}
			<-ctx.Done()
			return nil, context.Cause(ctx)
		}
		return nil, errNotFound
	})
	if err := c.run(); !errors.Is(err, ErrStopped) {
		return 1
	}
	return 0
}

// The plugin reads a range of a file itself, a few lines a call: whole
// lines only, the unfinished last one left for later, each metered on from
// where the call before left off; a line whose items are too large to
// answer is answered by their ids.
func TestThePluginReadsTheLinesOfARange(t *testing.T) {
	p := startAs(t, "reading")
	const whole = "a\nbad\nhuge\nb\n"
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(whole+"unfinished"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := p.Meter()
	var at int64
	var ids, used []string
	for {
		got, err := p.ReadLines(app.LineRange{Path: path, From: at, To: int64(len(whole) + len("unfinished")), Lines: 2}, true, m)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			break
		}
		if len(got) > 2 {
			t.Fatalf("%d lines read at once, not at most 2", len(got))
		}
		for _, l := range got {
			at += l.Size
			for _, it := range l.Items {
				if it.GetKind() != nil && it.GetId() == "huge" {
					t.Fatal("an item too large was answered whole")
				}
				ids = append(ids, it.GetId())
			}
			for _, u := range l.Used {
				used = append(used, u.ID)
			}
		}
	}
	if at != int64(len(whole)) || strings.Join(ids, ",") != "a,huge,b" || strings.Join(used, ",") != "1,2,3,4" {
		t.Fatalf("read %d bytes, items %v, used %v", at, ids, used)
	}
}

// A plugin leaves the bytes of images out of what it reads, describing
// each instead, unless they are asked for.
func TestThePluginReadsImagesOnlyWhenAsked(t *testing.T) {
	p := startAs(t, "reading")
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte("picture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := app.LineRange{Path: path, To: 8}
	got, err := p.ReadLines(r, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	ims := got[0].Items[0].GetUser().GetImages()
	if len(ims) != 2 || ims[0].GetData() != nil || ims[0].GetMediaType() != "image/gif" || ims[0].GetSize() != uint64(len(gif)) || ims[0].GetWidth() != 1 || ims[1].GetMediaType() != "" {
		t.Fatalf("described as %v", ims)
	}
	r.Images = true
	if got, err = p.ReadLines(r, true, nil); err != nil {
		t.Fatal(err)
	}
	if ims := got[0].Items[0].GetUser().GetImages(); !bytes.Equal(ims[0].GetData(), gif) {
		t.Fatalf("asked for, read as %v", ims)
	}
}

// The title a line names its session with reaches the Node, as the agent
// read it, only where the lines are projected.
func TestThePluginTellsTheTitlesLinesGive(t *testing.T) {
	p := startAs(t, "reading")
	if !slices.Contains(p.about().GetCapabilities(), capTitles) {
		t.Fatal("the plugin did not declare transcript titles")
	}
	if slices.Contains(start(t).about().GetCapabilities(), capTitles) {
		t.Fatal("an agent without titles declared them")
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte("a\ntitle Fix login\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := app.LineRange{Path: path, To: 18}
	got, err := p.ReadLines(r, true, nil)
	if err != nil || len(got) != 2 || got[0].Title != "" || got[1].Title != "Fix login" {
		t.Fatalf("projected %+v, %v", got, err)
	}
	if got, err = p.ReadLines(r, false, nil); err != nil || got[1].Title != "" {
		t.Fatalf("not projected %+v, %v", got, err)
	}
}

// The Node takes from a plugin no lines beyond the range it asked for.
func TestLinesBeyondTheRangeAreRefused(t *testing.T) {
	p := startAs(t, "lying")
	if got, err := p.ReadLines(app.LineRange{Path: "/t", From: 0, To: 10}, true, nil); err == nil {
		t.Fatalf("took %d lines beyond the range", len(got))
	}
}

// A stream reads a range whole, in order, each chunk within its bounds and
// metered on from the one before; a line whose items are too large to
// answer is answered by their ids.
func TestThePluginStreamsTheLinesOfARange(t *testing.T) {
	p := startAs(t, "reading")
	var whole strings.Builder
	var want []string
	for i := range 50 {
		line := strconv.Itoa(i)
		if i == 20 {
			line = "huge"
		}
		whole.WriteString(line + "\n")
		want = append(want, line)
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(whole.String()+"unfinished"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := p.Meter()
	var at int64
	var ids []string
	used := 0
	err := p.StreamLines(t.Context(), app.LineRange{Path: path, To: int64(whole.Len() + len("unfinished")), Lines: 3}, true, m, func(got []app.LineRead) error {
		if len(got) > 3 {
			t.Errorf("%d lines in a chunk, not at most 3", len(got))
		}
		for _, l := range got {
			at += l.Size
			for _, it := range l.Items {
				ids = append(ids, it.GetId())
			}
			for _, u := range l.Used {
				if used++; u.ID != strconv.Itoa(used) {
					t.Errorf("line %d metered as %s", used, u.ID)
				}
			}
		}
		return nil
	})
	if err != nil || at != int64(whole.Len()) || strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("streamed %d bytes, %v: %v", at, ids, err)
	}
	if got := string(m.State()); got != "50" {
		t.Fatalf("the meter stands at %s, not 50", got)
	}
}

// A linewise agent's lines are metered apart as they are projected, and
// each line's usage still comes with it.
func TestALinewiseAgentsLinesAreMeteredApart(t *testing.T) {
	p := startAs(t, "linewise")
	if !p.Declares(reflect.TypeFor[app.Linewise]()) {
		t.Fatal("not declared linewise")
	}
	var whole strings.Builder
	for i := range 500 {
		fmt.Fprintf(&whole, "%d\n", i)
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(whole.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	m := p.Meter()
	n := 0
	err := p.StreamLines(t.Context(), app.LineRange{Path: path, To: int64(whole.Len()), Lines: 7}, true, m, func(got []app.LineRead) error {
		for _, l := range got {
			if len(l.Used) != 1 || l.Used[0].ID != strconv.Itoa(n) || l.Items[0].GetId() != strconv.Itoa(n) {
				t.Fatalf("line %d read as %v %v", n, l.Used, l.Items)
			}
			n++
		}
		return nil
	})
	if err != nil || n != 500 || len(m.State()) != 0 {
		t.Fatalf("metered %d lines, state %q: %v", n, m.State(), err)
	}
}

// A stream given up stops where it was given up, and a page read is
// answered while a stream waits for room.
func TestAStreamGivesWayAndStops(t *testing.T) {
	p := startAs(t, "reading")
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, []byte(strings.Repeat("a\n", 10000)), 0o600); err != nil {
		t.Fatal(err)
	}
	r := app.LineRange{Path: path, To: 20000, Lines: 10}
	stop := errors.New("stop")
	chunks := 0
	err := p.StreamLines(t.Context(), r, true, nil, func([]app.LineRead) error {
		if chunks++; chunks == 1 {
			// The stream holds its window meanwhile.
			if got, err := p.ReadLines(app.LineRange{Path: path, To: 4}, true, nil); err != nil || len(got) != 2 {
				t.Errorf("a read beside the stream got %d lines: %v", len(got), err)
			}
		}
		if chunks == 3 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || chunks != 3 {
		t.Fatalf("given up after %d chunks: %v", chunks, err)
	}
}

// The Node takes from a plugin no chunk beyond a stream's range, nor more
// chunks than it has room for.
func TestAStreamBeyondItsBoundsIsRefused(t *testing.T) {
	p := startAs(t, "lying")
	each := func([]app.LineRead) error { return nil }
	if err := p.StreamLines(t.Context(), app.LineRange{Path: "/t", To: 6}, true, nil, each); err == nil {
		t.Fatal("took lines beyond the range")
	}
	// The first chunk held, the plugin's chunks outrun the room granted.
	held := false
	hold := func([]app.LineRead) error {
		if !held {
			held = true
			time.Sleep(100 * time.Millisecond)
		}
		return nil
	}
	if err := p.StreamLines(t.Context(), app.LineRange{Path: "/t", To: 100}, true, nil, hold); !errors.Is(err, errOverrun) {
		t.Fatalf("took chunks beyond the window: %v", err)
	}
}

// BenchmarkReadThroughThePlugin measures reading a long transcript whole
// through the plugin, projected and metered, as when it is first opened.
func BenchmarkReadThroughThePlugin(b *testing.B) {
	b.Setenv(asPlugin, "reading")
	p, err := Start(b.Context(), "test", []string{os.Args[0]}, Init{Dir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer p.Close()
	var file bytes.Buffer
	for i := 0; file.Len() < 32<<20; i++ {
		fmt.Fprintf(&file, "%d %s\n", i, strings.Repeat("x", 2<<10+i%(8<<10)))
	}
	path := filepath.Join(b.TempDir(), "t.jsonl")
	if err := os.WriteFile(path, file.Bytes(), 0o600); err != nil {
		b.Fatal(err)
	}
	size := int64(file.Len())
	b.SetBytes(size)
	for b.Loop() {
		m := p.Meter()
		for at := int64(0); at < size; {
			got, err := p.ReadLines(app.LineRange{Path: path, From: at, To: size}, true, m)
			if err != nil || len(got) == 0 {
				b.Fatal(len(got), err)
			}
			for _, l := range got {
				at += l.Size
			}
		}
	}
}

func TestPluginTitlesAreBoundedAndDeclared(t *testing.T) {
	p := startAs(t, "reading")
	path := filepath.Join(t.TempDir(), "t.jsonl")
	line := "title " + strings.Repeat("界", 300) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := p.ReadLines(app.LineRange{Path: path, To: int64(len(line))}, true, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("read %v, %v", got, err)
	}
	if title := got[0].Title; title == "" || len(title) > 200 || !utf8.ValidString(title) {
		t.Fatalf("title %q", title)
	}
	var streamed []app.LineRead
	if err := p.StreamLines(t.Context(), app.LineRange{Path: path, To: int64(len(line))}, true, nil, func(lines []app.LineRead) error {
		streamed = append(streamed, lines...)
		return nil
	}); err != nil || len(streamed) != 1 || streamed[0].Title != got[0].Title {
		t.Fatalf("streamed titles %v, %v", streamed, err)
	}
	liar := startAs(t, "lying")
	got, err = liar.ReadLines(app.LineRange{To: 12}, true, nil)
	if err != nil || len(got) != 2 || got[0].Title != "" {
		t.Fatalf("undeclared title: %v, %v", got, err)
	}
}

func (readingAgent) ContextWindows(_ context.Context, entries []*apppb.PluginContextWindow) ([]int64, error) {
	windows := make([]int64, len(entries))
	for i, e := range entries {
		windows[i] = e.GetCatalogWindow()
	}
	return windows, nil
}

func TestContextWindowsCrossThePluginBoundaryInOrder(t *testing.T) {
	p := startAs(t, "reading")
	if !p.Declares(reflect.TypeFor[app.ContextWindowResolver]()) {
		t.Fatal("missing context-windows capability")
	}
	got, err := p.ContextWindows(t.Context(), []*apppb.PluginContextWindow{{CatalogWindow: 200_000}, {}, {CatalogWindow: 1_000_000}})
	if err != nil || !slices.Equal(got, []int64{200_000, 0, 1_000_000}) {
		t.Fatalf("windows %v, %v", got, err)
	}
}
