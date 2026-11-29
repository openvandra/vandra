package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// longLines are lines from..to of a transcript long enough to be shown
// from its tail, an item each, named by its number.
func longLines(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		fmt.Fprintf(&b, "%07d%s\n", i, strings.Repeat("x", 4<<10))
	}
	return b.String()
}

// lineID is the id of item i of longLines.
func lineID(i int) string { return fmt.Sprintf("%07d%s", i, strings.Repeat("x", 4<<10)) }

// end is an offset past any log's head: a read from it reads nothing.
const end = ^uint64(0)

// gatedAgent is listAgent whose line lineID(at) is projected only once
// gate is closed: indexing from before it waits for it.
type gatedAgent struct {
	listAgent
	gate chan struct{}
	at   *int
}

func (a gatedAgent) Project(line []byte) ([]*apppb.Item, error) {
	if strings.HasPrefix(string(line), fmt.Sprintf("%07d", *a.at)) {
		<-a.gate
	}
	return a.listAgent.Project(line)
}

// tailFixture is a Node's transcripts of a gatedAgent over a cache that
// outlives it.
type tailFixture struct {
	*transcriptFixture
	agent gatedAgent
	cache *memTranscripts
}

func newTailFixture(t *testing.T) *tailFixture {
	f := &tailFixture{transcriptFixture: newTranscriptFixture(t), cache: newMemTranscripts()}
	f.agent = gatedAgent{f.transcriptFixture.agent, make(chan struct{}), new(int)}
	f.tr = f.transcripts()
	t.Cleanup(f.open)
	return f
}

// open lets indexing from the start go on.
func (f *tailFixture) open() {
	select {
	case <-f.agent.gate:
	default:
		close(f.agent.gate)
	}
}

func (f *tailFixture) transcripts() *transcripts {
	tr := newTranscripts(sessionsOf(f.agent), embedded, newFollower())
	tr.cache = func() TranscriptIndex { return f.cache }
	return tr
}

func (f *tailFixture) page(tr *transcripts, from uint64, limit int) (state.LogPage, []string) {
	f.t.Helper()
	page, err := tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), from, limit, 1<<30)
	if err != nil {
		f.t.Fatal(err)
	}
	var ids []string
	for _, e := range render(f.t, page.Entries...) {
		ids = append(ids, strings.TrimPrefix(e, "user:"))
	}
	return page, ids
}

// whole reads tr's transcript once indexed whole.
func (f *tailFixture) whole(tr *transcripts) state.LogPage {
	f.t.Helper()
	page, err := tr.readLog(context.Background(), transcript(sid), 0, 1, 1<<30)
	if err != nil {
		f.t.Fatal(err)
	}
	return page
}

// A long transcript opened cold shows its latest items at once, and the
// items before them as they are read back, before it is indexed whole: at
// offsets that hold once it is, under the same epoch, and after a restart.
func TestALongTranscriptShowsItsTailFirst(t *testing.T) {
	const n = 4500
	f := newTailFixture(t)
	f.appendLines(longLines(0, n))
	ctx := context.Background()

	first, _ := f.page(f.tr, end, 0)
	if first.Start == 0 || first.Head-first.Start < tailItems || first.Head-first.Start >= n {
		t.Fatalf("shown first from %d to %d", first.Start, first.Head)
	}
	_, ids := f.page(f.tr, first.Head-2, 2)
	equal(t, ids, lineID(n-2), lineID(n-1))
	back, ids := f.page(f.tr, first.Head-1500, 2)
	equal(t, ids, lineID(n-1500), lineID(n-1499))
	if back.Epoch != first.Epoch || back.Start > back.Head-1500 {
		t.Fatalf("read back from %d to %d", back.Start, back.Head)
	}

	f.appendLines(longLines(n, n+1))
	added, err := f.tr.refresh(ctx, sid)
	if err != nil || len(added) != 1 || added[0] != lineID(n) {
		t.Fatalf("handed out %d items appended: %v", len(added), err)
	}

	f.open()
	whole := f.whole(f.tr)
	if whole.Epoch != first.Epoch || whole.Head != first.Head+1 || whole.Start != whole.Head-(n+1) {
		t.Fatalf("indexed whole from %d to %d, first shown %d to %d", whole.Start, whole.Head, first.Start, first.Head)
	}
	for _, tr := range []*transcripts{f.tr, f.transcripts()} {
		page, ids := f.page(tr, whole.Start, 1)
		equal(t, ids, lineID(0))
		_, ids = f.page(tr, first.Head-1500, 1)
		equal(t, ids, lineID(n-1500))
		_, ids = f.page(tr, first.Head-1, 2)
		equal(t, ids, lineID(n-1), lineID(n))
		if page.Epoch != first.Epoch || page.Start != whole.Start {
			t.Fatalf("restarted from %d, not %d", page.Start, whole.Start)
		}
	}
}

// A read reads back within a bound, and only near what was read back:
// the log's start moves down as reads go on, and what was read back stays
// where it was read.
func TestReadingBackIsBounded(t *testing.T) {
	defer func(was int64) { backRead = was }(backRead)
	backRead = 2 << 20
	const n = 4096 + 2000
	f := newTailFixture(t)
	f.appendLines(longLines(0, n))
	first, _ := f.page(f.tr, end, 0)
	if far, _ := f.page(f.tr, first.Head-n+10, 1); far.Start != first.Start {
		t.Fatalf("read back to %d for a read far before %d", far.Start, first.Start)
	}
	page, ids := f.page(f.tr, first.Start-1, 1)
	if page.Start >= first.Start || page.Start <= page.Head-n {
		t.Fatalf("read back from %d to %d, first %d", page.Start, page.Head, first.Start)
	}
	equal(t, ids, lineID(int(first.Start-1-(page.Head-n))))
	again, _ := f.page(f.tr, page.Start-1, 1)
	if again.Start >= page.Start || page.Start-again.Start > 1500 {
		t.Fatalf("read back to %d from %d, bound %d bytes", again.Start, page.Start, backRead)
	}
	_, ids = f.page(f.tr, page.Start, 1)
	equal(t, ids, lineID(int(page.Start-(page.Head-n))))
}

// A transcript rewritten while it is indexed behind its tail is shown
// afresh, under another epoch.
func TestATranscriptRewrittenBehindItsTailIsShownAfresh(t *testing.T) {
	f := newTailFixture(t)
	f.open()
	f.appendLines(longLines(0, 4500))
	first, _ := f.page(f.tr, 0, 1)
	f.rewrite("a\nb\n")
	page, ids := f.page(f.tr, 0, 10)
	if page.Epoch == first.Epoch || page.Start != 0 || page.Head != 2 {
		t.Fatalf("rewritten, shown from %d to %d, same epoch %v", page.Start, page.Head, page.Epoch == first.Epoch)
	}
	equal(t, ids, "a", "b")
	if _, err := f.tr.readLog(context.Background(), transcript(sid), 0, 10, 1<<20); err != nil {
		t.Fatal(err)
	}
}

// A transcript that grew far past its cached index while the Node was
// down shows its new end at once, under an epoch of its own, and its
// items before, read back or as indexed, at offsets that hold: the items
// indexed before stand in order, shifted on as heads says.
func TestATranscriptGrownWhileDownShowsItsEndFirst(t *testing.T) {
	const had, n = 1000, 6000
	f := newTailFixture(t)
	f.open()
	f.appendLines(longLines(0, had))
	before := f.whole(f.tr)
	if before.Start != 0 || before.Head != had {
		t.Fatalf("indexed from %d to %d", before.Start, before.Head)
	}

	f.agent.gate, *f.agent.at = make(chan struct{}), had
	f.appendLines(longLines(had, n))
	tr := f.transcripts()
	first, _ := f.page(tr, end, 0)
	if first.Epoch == before.Epoch || first.Head-first.Start >= n-had {
		t.Fatalf("shown from %d to %d, same epoch %v", first.Start, first.Head, first.Epoch == before.Epoch)
	}
	_, ids := f.page(tr, first.Head-1, 1)
	equal(t, ids, lineID(n-1))
	_, ids = f.page(tr, first.Head-1500, 1)
	equal(t, ids, lineID(n-1500))

	f.open()
	whole := f.whole(tr)
	if whole.Epoch != first.Epoch || whole.Head != first.Head || whole.Start != whole.Head-n {
		t.Fatalf("indexed whole from %d to %d, first shown %d to %d", whole.Start, whole.Head, first.Start, first.Head)
	}
	h := tr.heads()[sid]
	if string(h.prev) != string(before.Epoch[:]) || h.shift != whole.Start-before.Start {
		t.Fatalf("heads %+v", h)
	}
	for _, tr := range []*transcripts{tr, f.transcripts()} {
		page, ids := f.page(tr, whole.Start+had/2, 1)
		equal(t, ids, lineID(had/2))
		_, ids = f.page(tr, first.Head-1500, 1)
		equal(t, ids, lineID(n-1500))
		if page.Epoch != first.Epoch || page.Start != whole.Start {
			t.Fatalf("restarted from %d, not %d", page.Start, whole.Start)
		}
	}
}
