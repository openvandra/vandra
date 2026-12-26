package app

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// memTranscripts is a TranscriptIndex in memory, for several transcripts
// to be indexed at once as the Node's own is.
type memTranscripts struct {
	mu    sync.Mutex
	heads map[string]TranscriptHead
	marks map[string][]TranscriptMark
	usage map[string]map[int]Usage
}

func newMemTranscripts() *memTranscripts {
	return &memTranscripts{heads: map[string]TranscriptHead{}, marks: map[string][]TranscriptMark{}, usage: map[string]map[int]Usage{}}
}

func (c *memTranscripts) Head(key string) (TranscriptHead, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h, ok := c.heads[key]
	return h, ok, nil
}

func (c *memTranscripts) Mark(key string, item int) (TranscriptMark, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	marks := c.marks[key]
	i, found := slices.BinarySearchFunc(marks, item, func(m TranscriptMark, item int) int { return m.Item - item })
	if found {
		return marks[i], true, nil
	}
	if i == 0 {
		return TranscriptMark{}, false, nil
	}
	return marks[i-1], true, nil
}

func (c *memTranscripts) Usage(key string, from, to int) (map[int]Usage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[int]Usage{}
	for i := from; i < to; i++ {
		if u, ok := c.usage[key][i]; ok {
			out[i] = Usage{Provider: u.Provider, Through: u.Through, Model: u.Model, At: u.At, Tokens: u.Tokens, Unpriced: u.Unpriced, Window: u.Window}
		}
	}
	return out, nil
}

func (c *memTranscripts) Save(key string, from int, h TranscriptHead, marks []TranscriptMark, usage map[int]Usage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.usage[key] == nil {
		c.usage[key] = map[int]Usage{}
	}
	if h, ok := c.heads[key]; ok && from < h.Items {
		c.marks[key] = slices.DeleteFunc(c.marks[key], func(m TranscriptMark) bool { return m.Item >= from })
		maps.DeleteFunc(c.usage[key], func(i int, _ Usage) bool { return i >= from })
	}
	c.marks[key] = append(c.marks[key], marks...)
	maps.Copy(c.usage[key], usage)
	h.Segments = slices.Clone(h.Segments)
	c.heads[key] = h
	return nil
}

// countedAgent counts the lines it projects.
type countedAgent struct {
	modelAgent
	projected *atomic.Int64
}

func (a countedAgent) LineTitle(line []byte) string {
	title, ok := strings.CutPrefix(strings.TrimSpace(string(line)), "title:")
	if !ok {
		return ""
	}
	return title
}

func (a countedAgent) Project(line []byte) ([]*apppb.Item, error) {
	a.projected.Add(1)
	return a.modelAgent.Project(line)
}

// cachedFixture is a Node's transcripts over a cache that outlives it.
type cachedFixture struct {
	t     *testing.T
	agent countedAgent
	cache TranscriptIndex
	tr    *transcripts
}

func newCachedFixture(t *testing.T) *cachedFixture {
	f := &cachedFixture{t: t, agent: countedAgent{modelAgent{listAgent{dir: t.TempDir()}}, &atomic.Int64{}}, cache: newMemTranscripts()}
	f.restart()
	return f
}

func (f *cachedFixture) restart() {
	f.tr = f.transcripts(f.cache)
}

func (f *cachedFixture) transcripts(cache TranscriptIndex) *transcripts {
	tr := newTranscripts(sessionsOf(f.agent), embedded, newFollower())
	tr.cache = func() TranscriptIndex { return cache }
	return tr
}

func (f *cachedFixture) write(content string, flag int) {
	f.t.Helper()
	file, err := os.OpenFile(f.agent.Transcript(SessionRef{ID: sid}).Path, os.O_WRONLY|os.O_CREATE|flag, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteString(content); err != nil {
		f.t.Fatal(err)
	}
}

// all reads the whole transcript from tr, a page at a time.
func (f *cachedFixture) all(tr *transcripts) state.LogPage {
	f.t.Helper()
	var all state.LogPage
	for {
		page, err := tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), uint64(len(all.Entries)), 50, 1<<20)
		if err != nil {
			f.t.Fatal(err)
		}
		all.Epoch, all.Head = page.Epoch, page.Head
		if len(page.Entries) == 0 {
			return all
		}
		all.Entries = append(all.Entries, page.Entries...)
	}
}

// usageLines are lines from..to of a transcript of requests, the model
// named every seventh line.
func usageLines(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		switch i % 14 {
		case 0:
			b.WriteString("model=claude-sonnet-4-5\n")
		case 7:
			b.WriteString("model=an-unknown-model\n")
		}
		fmt.Fprintf(&b, "use:r%d:%d\n", i, 1000*i)
	}
	return b.String()
}

// A transcript indexed in part before a restart is indexed on from where
// it was, not again, and reads as it would read indexed whole: the meter
// resumes knowing the model earlier lines named.
func TestTranscriptIndexResumesAcrossRestart(t *testing.T) {
	f := newCachedFixture(t)
	f.write(usageLines(0, 300), os.O_APPEND)
	if err := f.tr.warm(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	f.write(usageLines(300, 600), os.O_APPEND)

	f.restart()
	f.agent.projected.Store(0)
	added, err := f.tr.refresh(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 300 || added[0] != "usage:r300" {
		t.Fatalf("handed out %d items from %v", len(added), added[:min(len(added), 1)])
	}
	if n := f.agent.projected.Load(); n > int64(len(strings.Split(usageLines(300, 600), "\n"))) {
		t.Fatalf("projected %d lines to index the 300 appended", n)
	}

	f.agent.projected.Store(0)
	page, err := f.tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), 599, 1, 1<<20)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("last page: %d entries, %v", len(page.Entries), err)
	}
	if n := f.agent.projected.Load(); n > 2*markItems {
		t.Fatalf("projected %d lines to read the last item", n)
	}

	resumed := f.all(f.tr)
	whole := f.all(f.transcripts(nil))
	if resumed.Epoch != whole.Epoch || resumed.Head != 600 || resumed.Head != whole.Head {
		t.Fatalf("resumed head %d, whole %d, same epoch %v", resumed.Head, whole.Head, resumed.Epoch == whole.Epoch)
	}
	for i := range whole.Entries {
		if !bytes.Equal(resumed.Entries[i], whole.Entries[i]) {
			t.Fatalf("item %d resumed %v, whole %v", i, render(t, resumed.Entries[i]), render(t, whole.Entries[i]))
		}
	}
}

// A file rewritten while the Node was down, shorter or to the same size,
// is indexed again under a new epoch, even if it starts as it did.
func TestTranscriptChangedWhileDownIsIndexedAgain(t *testing.T) {
	f := newCachedFixture(t)
	f.write("use:a:1\nuse:b:1\n", os.O_APPEND)
	first := f.all(f.tr)

	f.write("use:a:1\nuse:c:1\n", os.O_TRUNC)
	f.restart()
	same := f.all(f.tr)
	if same.Epoch == first.Epoch {
		t.Fatal("same epoch for a file of the same size with other bytes")
	}
	equal(t, render(t, same.Entries...), "unknown:usage:a", "unknown:usage:c")

	f.write("use:d:1\n", os.O_TRUNC)
	f.restart()
	shrunk := f.all(f.tr)
	if shrunk.Epoch == same.Epoch || shrunk.Head != 1 {
		t.Fatalf("shrunk: head %d, same epoch %v", shrunk.Head, shrunk.Epoch == same.Epoch)
	}
	equal(t, render(t, shrunk.Entries...), "unknown:usage:d")
}

// A restart between indexing a title and publishing it must not lose it.
func TestCachedTranscriptRetainsItsTitleAcrossRestart(t *testing.T) {
	f := newCachedFixture(t)
	f.write("title:Fix login\n", os.O_APPEND)
	if err := f.tr.warm(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	f.restart()
	f.agent.projected.Store(0)
	if err := f.tr.warm(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	titles := f.tr.titles()
	if title := titles[sid]; title == nil || *title != "Fix login" {
		t.Fatalf("restored titles %v", titles)
	}
	if n := f.agent.projected.Load(); n != 0 {
		t.Fatalf("reread %d cached lines", n)
	}
}

type throughAgent struct{ listAgent }

func (throughAgent) Project(line []byte) ([]*apppb.Item, error) {
	id, n, ok := useLine(line)
	if !ok {
		return nil, errSkippedLine
	}
	return []*apppb.Item{{Id: "usage:" + id, Kind: &apppb.Item_Usage{Usage: &apppb.Usage{Input: n}}}}, nil
}

func (throughAgent) Ledger(context.Context) ([]LedgerFile, error) { return nil, nil }
func (throughAgent) Meter() Meter                                 { return throughMeter{} }

type throughMeter struct{}

func (throughMeter) State() []byte       { return nil }
func (throughMeter) Resume([]byte) error { return nil }
func (throughMeter) Line(line []byte) []Usage {
	id, n, ok := useLine(line)
	if !ok {
		return nil
	}
	return []Usage{{
		ID:       id,
		Provider: "vandra-relay",
		Through:  "relay",
		Model:    "gpt-5.3-codex",
		Tokens:   Tokens{Input: n},
		Window:   128000,
	}}
}

// A transcript read back from the cache keeps Through and Window so
// requests through a Vandra provider are priced with its current book.
func TestCachedTranscriptKeepsThroughAndWindowForPricing(t *testing.T) {
	agent := throughAgent{listAgent{dir: t.TempDir()}}
	if err := os.WriteFile(agent.Transcript(SessionRef{ID: sid}).Path, []byte("use:r1:1000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := newMemTranscripts()
	tr := newTranscripts(sessionsOf(agent), embedded, newFollower())
	tr.cache = func() TranscriptIndex { return cache }
	book := newPriceBook(map[string]*apppb.Provider{
		"relay": relayAt(&apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}}),
	}, nil)
	tr.book = func() *priceBook { return book }

	// Warm saves the index to cache and clears in-memory usage.
	if err := tr.warm(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	page, err := tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), 0, 10, 1<<20)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("entries %d, err %v", len(page.Entries), err)
	}
	it := &apppb.Item{}
	if err := proto.Unmarshal(page.Entries[0], it); err != nil {
		t.Fatal(err)
	}
	u := it.GetUsage()
	if !u.GetPriced() || !u.GetEstimated() || u.GetCost() <= 0 || u.GetUnpriced() != apppb.UnpricedReason_UNPRICED_REASON_UNSPECIFIED {
		t.Fatalf("cached usage through relay was not priced: %v", u)
	}
	if u.GetWindow() != 128000 {
		t.Fatalf("cached usage window = %d, want 128000", u.GetWindow())
	}
}
