package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
)

// listAgent's transcript lines are comma-separated item ids; empty and "!"
// lines are unreadable and "big" is an item too large to send.
type listAgent struct{ dir string }

func (a listAgent) Turn(context.Context, SessionRef, Prompt, Output) error {
	return errors.New("no turns")
}

func (listAgent) Permissions() []*apppb.PermissionLevel { return nil }

func (a listAgent) Transcript(s SessionRef) Transcript {
	return Transcript{Path: filepath.Join(a.dir, s.ID)}
}

func (listAgent) History(context.Context, int) ([]Past, error) { return nil, nil }

// sessionsOf finds every session, with no working directory, run by a.
func sessionsOf(a Agent) func(context.Context, string) (SessionRef, Agent, bool, error) {
	return func(_ context.Context, id string) (SessionRef, Agent, bool, error) {
		return SessionRef{ID: id}, a, true, nil
	}
}

func (listAgent) Project(line []byte) ([]*apppb.Item, error) {
	if len(line) == 0 || bytes.HasPrefix(line, []byte("!")) {
		return nil, errors.New("unreadable")
	}
	var items []*apppb.Item
	for _, id := range strings.Split(string(line), ",") {
		text := id
		if id == "big" {
			text = strings.Repeat("x", state.DefaultLimits().MaxValue)
		}
		items = append(items, &apppb.Item{Id: id, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: text}}})
	}
	return items, nil
}

type recoveringTranscript struct {
	listAgent
	calls int
}

func (a *recoveringTranscript) Transcript(SessionRef) Transcript {
	a.calls++
	return Transcript{Unavailable: a.calls == 1}
}

func TestUnavailableTranscriptCannotAuthorizePoolRetry(t *testing.T) {
	agent := &recoveringTranscript{}
	tr := newTranscripts(sessionsOf(agent), embedded, newFollower())
	a := &App{transcripts: tr}
	attempt := &turn{ctx: t.Context(), record: &apppb.Turn{}}
	if a.poolQuiet(sid, attempt) || !attempt.submitted.Load() {
		t.Fatal("failed lookup treated as a quiet transcript")
	}
	for range 2 {
		if x, err := tr.index(t.Context(), sid); err != nil || x == nil || x.growing() != "" {
			t.Fatalf("valid empty transcript unavailable: %v", err)
		}
	}
	if agent.calls != 2 {
		t.Fatalf("got %d lookups, want a retry followed by a cache hit", agent.calls)
	}
}

type transcriptFixture struct {
	t     *testing.T
	agent listAgent
	tr    *transcripts
}

func newTranscriptFixture(t *testing.T) *transcriptFixture {
	a := listAgent{dir: t.TempDir()}
	return &transcriptFixture{t: t, agent: a, tr: newTranscripts(sessionsOf(a), embedded, newFollower())}
}

func (f *transcriptFixture) write(content string, flag int) {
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

func (f *transcriptFixture) appendLines(content string) { f.write(content, os.O_APPEND) }
func (f *transcriptFixture) rewrite(content string)     { f.write(content, os.O_TRUNC) }

func (f *transcriptFixture) read(from uint64, limit, maxBytes int) (state.LogPage, []string) {
	f.t.Helper()
	page, err := f.tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), from, limit, maxBytes)
	if err != nil {
		f.t.Fatal(err)
	}
	var ids []string
	for _, e := range render(f.t, page.Entries...) {
		ids = append(ids, strings.TrimPrefix(e, "user:"))
	}
	return page, ids
}

func TestTranscriptPagesAcrossLines(t *testing.T) {
	f := newTranscriptFixture(t)
	f.appendLines("a\nb,c,d\ne\n")
	page, ids := f.read(0, 100, 1<<20)
	if page.Head != 5 {
		t.Fatalf("head %d", page.Head)
	}
	equal(t, ids, "a", "b", "c", "d", "e")
	_, ids = f.read(2, 2, 1<<20)
	equal(t, ids, "c", "d")
	_, ids = f.read(3, 100, 1<<20)
	equal(t, ids, "d", "e")
	_, ids = f.read(1, 100, 1)
	equal(t, ids, "b")
	_, ids = f.read(5, 100, 1<<20)
	equal(t, ids)
}

func TestTranscriptIndexesLinesOnceFinished(t *testing.T) {
	f := newTranscriptFixture(t)
	if page, _ := f.read(0, 100, 1<<20); page.Head != 0 || len(page.Epoch) == 0 {
		t.Fatalf("missing file: %+v", page)
	}
	f.appendLines("a\nb")
	if page, _ := f.read(0, 100, 1<<20); page.Head != 1 {
		t.Fatalf("head with unfinished line %d", page.Head)
	}
	f.appendLines(",c\n")
	// What a read indexed is still handed out, for followers to be told.
	ids, err := f.tr.refresh(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, ids, "a", "b", "c")
	f.appendLines("d\n")
	f.read(0, 100, 1<<20)
	ids, err = f.tr.refresh(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, ids, "d")
	_, got := f.read(0, 100, 1<<20)
	equal(t, got, "a", "b", "c", "d")
}

func TestTranscriptEpochSurvivesRestartAndChangesOnRewrite(t *testing.T) {
	f := newTranscriptFixture(t)
	f.appendLines("a\nb\n")
	first, _ := f.read(0, 100, 1<<20)

	restarted, _ := (&transcriptFixture{t: t, agent: f.agent, tr: newTranscripts(sessionsOf(f.agent), embedded, newFollower())}).read(0, 100, 1<<20)
	if first.Epoch != restarted.Epoch {
		t.Fatal("epoch changed across restart")
	}

	f.rewrite("a\n")
	page, ids := f.read(0, 100, 1<<20)
	if page.Epoch == first.Epoch || page.Head != 1 {
		t.Fatalf("after rewrite: head %d, same epoch %v", page.Head, page.Epoch == first.Epoch)
	}
	equal(t, ids, "a")
}

func TestTranscriptSkipsUnreadableLinesAndOversizeItems(t *testing.T) {
	f := newTranscriptFixture(t)
	f.appendLines("a\n!garbage\n\nbig,b\n")
	page, ids := f.read(0, 100, 4<<20)
	equal(t, ids, "a", "unknown:big", "b")
	for _, e := range page.Entries {
		if len(e) > state.DefaultLimits().MaxValue {
			t.Fatalf("entry of %d bytes", len(e))
		}
	}
}

func TestTranscriptOfInvalidOrUnknownSessionIsEmpty(t *testing.T) {
	f := newTranscriptFixture(t)
	page, err := f.tr.ReadLog(context.Background(), keywire.Peer{}, transcript("../etc/passwd"), 0, 100, 1<<20)
	if err != nil || page.Head != 0 {
		t.Fatalf("page %+v, %v", page, err)
	}
	f.appendLines("a\n")
	f.tr.lookup = func(context.Context, string) (SessionRef, Agent, bool, error) { return SessionRef{}, nil, false, nil }
	page, err = f.tr.ReadLog(context.Background(), keywire.Peer{}, transcript(sid), 0, 100, 1<<20)
	if err != nil || page.Head != 0 {
		t.Fatalf("unknown session: %+v, %v", page, err)
	}
}

// forkAgent's transcripts start with parts of other files.
type forkAgent struct {
	listAgent
	copied []Part
}

func (a forkAgent) Transcript(s SessionRef) Transcript {
	t := a.listAgent.Transcript(s)
	t.Copied = a.copied
	return t
}

func TestTranscriptReadsCopiedPartsFirst(t *testing.T) {
	f := newTranscriptFixture(t)
	dir := f.agent.dir
	writeFile := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	grand := writeFile("grand", "a\nnot copied\n")
	orig := writeFile("orig", "b,c\nd\nafter the fork\n")
	agent := forkAgent{listAgent: f.agent, copied: []Part{
		{Path: grand, Size: int64(len("a\n"))},
		{Path: orig, Size: int64(len("b,c\nd\n"))},
		{Path: filepath.Join(dir, "deleted"), Size: 10},
	}}
	f.tr = newTranscripts(sessionsOf(agent), embedded, newFollower())
	f.appendLines("e\n")

	page, ids := f.read(0, 100, 1<<20)
	equal(t, ids, "a", "b", "c", "d", "e")
	_, ids = f.read(2, 2, 1<<20)
	equal(t, ids, "c", "d")
	_, ids = f.read(4, 100, 1<<20)
	equal(t, ids, "e")

	// Only the session's own file grows the transcript.
	if _, err := f.tr.refresh(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	writeFile("orig", "b,c\nd\nafter the fork\nmore\n")
	f.appendLines("f\n")
	added, err := f.tr.refresh(context.Background(), sid)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, added, "f")

	restarted := &transcriptFixture{t: t, agent: f.agent, tr: newTranscripts(sessionsOf(agent), embedded, newFollower())}
	again, ids := restarted.read(0, 100, 1<<20)
	if page.Epoch != again.Epoch {
		t.Fatal("epoch changed across restart")
	}
	equal(t, ids, "a", "b", "c", "d", "e", "f")

	// Without its copied parts it is another transcript.
	alone, _ := (&transcriptFixture{t: t, agent: f.agent, tr: newTranscripts(sessionsOf(f.agent), embedded, newFollower())}).read(0, 100, 1<<20)
	if alone.Epoch == page.Epoch {
		t.Fatal("same epoch without the copied parts")
	}
}

// embedded are the prices built into the Node.
func embedded() *prices.Prices { return prices.Embedded }
