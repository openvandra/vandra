package transcriptcache

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/node/sqlitedb"
)

func save(t *testing.T, x *Cache, from int, h app.TranscriptHead, marks []app.TranscriptMark, usage map[int]app.Usage) {
	t.Helper()
	if err := x.Save("k", from, h, marks, usage); err != nil {
		t.Fatal(err)
	}
}

func usageOf(model string, input int64) app.Usage {
	return app.Usage{Provider: "anthropic", Model: model, Tokens: app.Tokens{Input: input, Output: 1}}
}

// An index kept in parts reads back whole, and one started again from
// the start keeps nothing of the old.
func TestTranscriptIndexKeptInParts(t *testing.T) {
	x, _ := open(t)
	h := app.TranscriptHead{Epoch: []byte{1}, Begun: true, Items: 70, Meter: []byte("m"), Title: "Fix login",
		Segments: []app.TranscriptSegment{{Size: 10, Full: true, Probe: []byte{2}}, {Size: 500, Probe: []byte{3}}}}
	save(t, x, 0, h, []app.TranscriptMark{{Item: 0}, {Item: 64, Seg: 1, Line: 400, K: 1}}, map[int]app.Usage{3: usageOf("a", 5)})
	h.Items, h.Segments[1].Size = 140, 900
	save(t, x, 70, h, []app.TranscriptMark{{Item: 128, Seg: 1, Line: 800}}, map[int]app.Usage{100: usageOf("b", 6)})

	got, ok, err := x.Head("k")
	if err != nil || !ok || !reflect.DeepEqual(got, h) {
		t.Fatalf("head %+v %v %v", got, ok, err)
	}
	if m, ok, err := x.Mark("k", 127); err != nil || !ok || m != (app.TranscriptMark{Item: 64, Seg: 1, Line: 400, K: 1}) {
		t.Fatalf("mark before 127: %+v %v %v", m, ok, err)
	}
	if u, err := x.Usage("k", 0, 140); err != nil || !reflect.DeepEqual(u, map[int]app.Usage{3: usageOf("a", 5), 100: usageOf("b", 6)}) {
		t.Fatalf("usage %+v %v", u, err)
	}

	save(t, x, 0, app.TranscriptHead{Epoch: []byte{4}, Chained: true, Items: 1, Segments: []app.TranscriptSegment{{}, {Size: 5}}},
		[]app.TranscriptMark{{Item: 0}}, nil)
	if m, _, _ := x.Mark("k", 127); m != (app.TranscriptMark{}) {
		t.Fatalf("a mark outlived the rewrite: %+v", m)
	}
	if u, _ := x.Usage("k", 0, 140); len(u) != 0 {
		t.Fatalf("usage outlived the rewrite: %+v", u)
	}
	if _, ok, _ := x.Head("other"); ok {
		t.Fatal("a head for a transcript never kept")
	}
}

// A cache made before transcripts were indexed is made anew, not opened
// without their tables.
func TestCacheOfAnEarlierVersionIsMadeAnew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	old, err := sqlitedb.OpenCache(path, `CREATE TABLE files (path TEXT PRIMARY KEY)`, 15)
	if err != nil {
		t.Fatal(err)
	}
	_ = old.Close()
	x, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = x.Close() }()
	save(t, x, 0, app.TranscriptHead{Items: 1, Segments: []app.TranscriptSegment{{Size: 2}}}, []app.TranscriptMark{{}}, nil)
	if _, ok, err := x.Head("k"); err != nil || !ok {
		t.Fatalf("head %v %v", ok, err)
	}
}

// Past the bound, the transcript used least recently is dropped whole,
// and one older but used since survives.
func TestTranscriptsUsedLeastRecentlyAreDropped(t *testing.T) {
	x, _ := open(t)
	x.maxTranscripts = 2
	keep := func(key string) {
		t.Helper()
		h := app.TranscriptHead{Items: 2, Segments: []app.TranscriptSegment{{Size: 9}}}
		if err := x.Save(key, 0, h, []app.TranscriptMark{{}}, map[int]app.Usage{1: usageOf("m", 1)}); err != nil {
			t.Fatal(err)
		}
	}
	keep("used")
	keep("stale")
	keep("used")
	keep("new")
	if _, ok, _ := x.Head("stale"); ok {
		t.Fatal("the transcript used least recently outlived the bound")
	}
	if _, ok, _ := x.Mark("stale", 1); ok {
		t.Fatal("its marks outlived it")
	}
	if u, _ := x.Usage("stale", 0, 2); len(u) != 0 {
		t.Fatal("its usage outlived it")
	}
	for _, key := range []string{"used", "new"} {
		if _, ok, err := x.Head(key); err != nil || !ok {
			t.Fatalf("%s dropped: %v", key, err)
		}
	}
}

// An index kept by an earlier run is taken up by the next, whatever
// build it is, while its format is the same; one kept under another
// format is not.
func TestTranscriptIndexOfAnEarlierRunIsTakenUp(t *testing.T) {
	x, path := open(t)
	save(t, x, 0, app.TranscriptHead{Items: 1, Segments: []app.TranscriptSegment{{Size: 2}}}, []app.TranscriptMark{{}}, nil)
	_ = x.Close()
	x, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = x.Close() }()
	if h, ok, err := x.Head("k"); err != nil || !ok || h.Items != 1 {
		t.Fatalf("head of an earlier run: %+v %v %v", h, ok, err)
	}
	x.format++
	if _, ok, err := x.Head("k"); err != nil || ok {
		t.Fatalf("head of another format taken up: %v %v", ok, err)
	}
}

// Cached usage preserves every field pricing reads, including Through and
// Window, both before and after reopening the cache.
func TestTranscriptUsageKeepsThroughAndWindow(t *testing.T) {
	x, path := open(t)
	at := time.UnixMilli(1797775200000)
	want := app.Usage{
		At:       at,
		Provider: "vandra-relay1",
		Through:  "relay1",
		Model:    "gpt-5.3-codex",
		Tokens: app.Tokens{
			Input:              1000,
			CacheRead:          200,
			CacheWrite:         30,
			CacheWriteHour:     40,
			CacheWriteUnstated: 50,
			Output:             60,
		},
		Unpriced: true,
		Window:   258400,
	}
	save(t, x, 0, app.TranscriptHead{Items: 2, Segments: []app.TranscriptSegment{{Size: 10}}},
		[]app.TranscriptMark{{Item: 0}}, map[int]app.Usage{1: want})

	check := func(c *Cache) {
		t.Helper()
		got, err := c.Usage("k", 0, 2)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got[1], want) {
			t.Fatalf("usage got %+v, want %+v", got[1], want)
		}
	}
	check(x)

	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	check(reopened)
}

func TestUsageAfterCacheUpgrade(t *testing.T) {
	x, path := open(t)
	save(t, x, 0, app.TranscriptHead{Items: 1, Segments: []app.TranscriptSegment{{Size: 10}}}, nil, map[int]app.Usage{0: usageOf("old", 1)})
	downgradeCache(t, x)
	x = reopenCache(t, x, path)
	h, ok, err := x.Head("k")
	if err != nil || !ok || !h.Reindex {
		t.Fatalf("missing replay marker: %+v %v", h, err)
	}
	h.Items = 1
	save(t, x, 0, h, nil, map[int]app.Usage{0: usageOf("partial", 1)})
	if got, ok, err := x.Head("k"); err != nil || !ok || !got.Reindex {
		t.Fatalf("chunk published as complete: %+v %v", got, err)
	}
	want := app.Usage{Provider: "vandra-relay1", Through: "relay1", Model: "gpt-5.3-codex", Tokens: app.Tokens{Input: 100, Output: 10}, Window: 200000}
	save(t, x, 0, app.TranscriptHead{Items: 2, Segments: []app.TranscriptSegment{{Size: 10}}},
		[]app.TranscriptMark{{Item: 0}}, map[int]app.Usage{1: want})
	got, err := x.Usage("k", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got[1], want) {
		t.Fatalf("usage after v16 rebuild: got %+v, want %+v", got[1], want)
	}
}

func TestV16OriginWithoutUsage(t *testing.T) {
	x, path := open(t)
	h := app.TranscriptHead{Epoch: []byte{1}, Begun: true, Items: 2, Tailed: true, Cut: 10, Start: 9,
		Segments: []app.TranscriptSegment{{Size: 20, Probe: []byte{2}}}}
	save(t, x, 0, h, nil, nil)
	if err := x.Save("unknown", 0, h, nil, map[int]app.Usage{1: usageOf("old", 1)}); err != nil {
		t.Fatal(err)
	}
	downgradeCache(t, x)
	if _, err := x.w.Exec("UPDATE transcripts SET format = 99 WHERE key = 'unknown'"); err != nil {
		t.Fatal(err)
	}
	x = reopenCache(t, x, path)
	if _, ok, err := x.Head("unknown"); err != nil || ok {
		t.Fatalf("unknown format accepted: %v %v", ok, err)
	}
	h.Items, h.Reindex = 0, true
	if got, ok, err := x.Head("k"); err != nil || !ok || !reflect.DeepEqual(got, h) {
		t.Fatalf("lost origin without usage: %+v %v", got, err)
	}
}
