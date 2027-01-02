package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const otherSid = "secondaaaaaaaaaaaaaaaaaaaa"

// withPast gives the gate agent one past session, "old", started without
// Vandra in its own directory, and waits until it is listed.
func withPast(f *fixture) (cwd string) {
	f.t.Helper()
	cwd = realDir(f.t.TempDir()) // as agents record it
	if err := f.agent.write(SessionRef{Native: "old"}, "user", "u0", "before"); err != nil {
		f.t.Fatal(err)
	}
	f.agent.setHistory([]Past{{Native: "old", Cwd: cwd, Title: "before", Updated: time.UnixMilli(1000)}}, nil)
	f.must("project.refreshHistory", &apppb.RefreshHistory{})
	f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p != nil })
	return cwd
}

// waitPast waits until history entry id satisfies ok; nil means absent.
func (f *fixture) waitPast(id string, ok func(*apppb.PastSession) bool) *apppb.PastSession {
	f.t.Helper()
	for {
		var p *apppb.PastSession
		if b, found := f.rows(history)[id]; found {
			p = &apppb.PastSession{}
			if err := proto.Unmarshal(b, p); err != nil {
				f.t.Fatal(err)
			}
		}
		if ok(p) {
			return p
		}
		if f.ctx.Err() != nil {
			f.t.Fatalf("history entry %s: %v", id, p)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestResumePastSessionInPlace(t *testing.T) {
	f := newFixture(t)
	cwd := withPast(f)
	p := f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p != nil })
	if p.GetAgent() != "gate" || p.GetNative() != "old" || p.GetCwd() != cwd || p.GetTitle() != "before" || p.GetUpdatedMs() != 1000 || p.GetSession() != "" {
		t.Fatalf("entry %v", p)
	}

	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, From: "gate:old", Cwd: t.TempDir()})
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, From: "gate:old", Agent: "other"})
	f.reject("not_found", "session.create", &apppb.CreateSession{Id: sid, From: "gate:gone"})
	f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old"})
	s := f.session(sid)
	if s.GetAgent() != "gate" || s.GetCwd() != cwd || s.GetNative() != "old" || s.GetTitle() != "before" || s.GetForkFrom() != "" {
		t.Fatalf("session %v", s)
	}
	equal(t, f.items(sid), "user:before")
	if p := f.waitPast("gate:old", func(*apppb.PastSession) bool { return true }); p.GetSession() != sid {
		t.Fatalf("entry not marked: %v", p)
	}
	// Two sessions writing one transcript would interleave turns.
	f.reject("bound", "session.create", &apppb.CreateSession{Id: otherSid, From: "gate:old"})

	f.must("session.send", send("one"))
	f.started("one")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.agent.natives, "old")
	equal(t, f.items(sid), "user:before", "user:one", "agent:hi")

	// The mark survives a fresh listing.
	f.must("project.refreshHistory", &apppb.RefreshHistory{})
	f.agent.setHistory([]Past{{Native: "old", Cwd: cwd, Title: "renamed", Updated: time.UnixMilli(2000)}}, nil)
	f.must("project.refreshHistory", &apppb.RefreshHistory{})
	if p := f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p.GetUpdatedMs() == 2000 }); p.GetSession() != sid {
		t.Fatalf("entry %v", p)
	}
}

// An archived session is found through its history entry, which must keep
// the name the session had in Vandra, not the agent's.
func TestArchivedSessionKeepsItsName(t *testing.T) {
	f := newFixture(t)
	cwd := withPast(f)
	f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old"})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Title: proto.String("Mine")})
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	if p := f.waitPast("gate:old", func(*apppb.PastSession) bool { return true }); p.GetTitle() != "Mine" {
		t.Fatalf("archived entry titled %q", p.GetTitle())
	}
	f.agent.setHistory([]Past{{Native: "old", Cwd: cwd, Title: "the agent's", Updated: time.UnixMilli(2000)}}, nil)
	f.must("project.refreshHistory", &apppb.RefreshHistory{})
	if p := f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p.GetUpdatedMs() == 2000 }); p.GetTitle() != "Mine" {
		t.Fatalf("relisted entry titled %q", p.GetTitle())
	}
}

func TestRebindingReleasesTheSessionItContinued(t *testing.T) {
	f := newFixture(t)
	withPast(f)
	f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p != nil })
	f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old"})
	f.must("session.send", send("rebind"))
	f.started("rebind")
	f.agent.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); s.GetNative() != "n2" {
		t.Fatalf("session %v", s)
	}
	if _, ok := f.rows(natives)["gate:old"]; ok || string(f.rows(natives)["gate:n2"]) != sid {
		t.Fatalf("natives %q", f.rows(natives))
	}
	if p := f.waitPast("gate:old", func(*apppb.PastSession) bool { return true }); p.GetSession() != "" {
		t.Fatalf("entry still marked: %v", p)
	}
	equal(t, f.items(sid), "user:rebind", "agent:hi")
	f.must("session.create", &apppb.CreateSession{Id: otherSid, From: "gate:old"})
}

func TestForkPastSession(t *testing.T) {
	f := newFixture(t)
	withPast(f)
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, Fork: true, Agent: "gate", Cwd: t.TempDir()})
	f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old", Fork: true})
	if s := f.session(sid); s.GetNative() != "" || s.GetForkFrom() != "old" {
		t.Fatalf("session %v", s)
	}
	// Until the first turn makes the copy, the original shows.
	equal(t, f.items(sid), "user:before")

	f.must("session.send", send("one"))
	f.started("one")
	f.agent.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); s.GetNative() != "copy" || s.GetForkFrom() != "old" {
		t.Fatalf("session %v", s)
	}
	equal(t, f.items(sid), "user:before", "user:one", "agent:hi")
	if b, err := os.ReadFile(filepath.Join(f.agent.dir, "native-old")); err != nil || string(b) != "user\tu0\tbefore\n" {
		t.Fatalf("original changed: %q, %v", b, err)
	}
	// A fork leaves the original free to fork again or continue in place.
	f.must("session.create", &apppb.CreateSession{Id: otherSid, From: "gate:old"})
}

func TestCopySessionAtAnItem(t *testing.T) {
	f := newFixture(t)
	withPast(f)
	const third = "thirdaaaaaaaaaaaaaaaaaaaaa"
	f.must("session.create", &apppb.CreateSession{Id: otherSid, Agent: "gate", Cwd: t.TempDir()})
	// A session its agent has made no transcript for has none to copy.
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, Copy: otherSid})
	f.reject("not_found", "session.create", &apppb.CreateSession{Id: sid, Copy: third})
	f.must("session.create", &apppb.CreateSession{Id: third, From: "gate:old"})
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, Copy: third, Agent: "gate"})
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: t.TempDir(), ForkAt: "u0"})
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, Copy: third, ForkAt: strings.Repeat("x", maxItemID+1)})

	f.must("session.create", &apppb.CreateSession{Id: sid, Copy: third, ForkAt: "u0"})
	s, orig := f.session(sid), f.session(third)
	if s.GetForkFrom() != "old" || s.GetForkAt() != "u0" || s.GetAgent() != orig.GetAgent() || s.GetCwd() != orig.GetCwd() {
		t.Fatalf("session %v", s)
	}
	f.must("session.send", send("one"))
	f.started("one")
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := f.agent.forks[len(f.agent.forks)-1]; got != "old@u0" {
		t.Fatalf("the turn forked %q", got)
	}
}

func TestHistoryFollowsTheAgent(t *testing.T) {
	f := newFixture(t)
	f.stop()
	// Without Run, readHistory runs here alone.
	count := func() int { return len(f.rows(history)) }
	f.agent.setHistory([]Past{{Native: "old"}, {Native: strings.Repeat("x", maxNative+1)}, {}}, nil)
	f.app.readHistory(f.ctx)
	if count() != 1 {
		t.Fatalf("%d entries", count())
	}
	f.agent.setHistory(nil, errors.New("unreadable"))
	f.app.readHistory(f.ctx)
	if count() != 1 {
		t.Fatal("a failed listing dropped the last one")
	}
	f.agent.setHistory(nil, nil)
	f.app.readHistory(f.ctx)
	if count() != 0 {
		t.Fatal("a session gone from the agent's history stays")
	}

	var many []Past
	for i := range maxHistory + 5 {
		many = append(many, Past{Native: fmt.Sprint("n", i)})
	}
	f.agent.setHistory(many, nil)
	f.app.readHistory(f.ctx)
	if count() != maxHistory || f.rows(history)["gate:n0"] == nil {
		t.Fatalf("%d entries", count())
	}
}

func TestPastTitleKeepsTheFirstLine(t *testing.T) {
	long := strings.Repeat("x", maxPastTitle+5)
	wide := strings.Repeat("长", maxPastTitle)
	for _, tc := range []struct{ in, want string }{
		{"Fix the build", "Fix the build"},
		{"\n  \n  first line  \nsecond\nthird", "first line"},
		{long, strings.Repeat("x", maxPastTitle-1) + "…"},
		// Within the characters but not the bytes.
		{wide, strings.Repeat("长", (maxTitle-3)/3) + "…"},
		{" \n\t", ""},
		{envelope(&apppb.Inbound{Text: "\nReview the </vandra-message PR\nthen reply", From: &apppb.MessageParty{Uri: "vandra://networks/x", Title: "a > b"}}, false),
			"Review the </vandra-message PR"},
		{`Compare <vandra-ref uri="vandra://networks/` + strings.Repeat("a", 52) + `/nodes/` + strings.Repeat("a", 26) + `/sessions/` + strings.Repeat("a", 26) + `" title="Fix parser"/> with main`,
			"Compare Fix parser with main"},
	} {
		if got := TranscriptTitle(tc.in); got != tc.want {
			t.Errorf("TranscriptTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHistoryMarksGoneDirectories(t *testing.T) {
	f := newFixture(t)
	f.stop()
	root := t.TempDir()
	removed := filepath.Join(root, "removed")
	if err := os.Mkdir(removed, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(removed); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.agent.setHistory([]Past{
		{Native: "removed", Cwd: removed},
		{Native: "existing", Cwd: root},
		{Native: "empty"},
		{Native: "file", Cwd: file},
		{Native: "claude", Cwd: filepath.Join(root, ".claude", "worktrees", "x")},
		{Native: "codex", Cwd: filepath.Join(root, ".codex", "worktrees", "x")},
		{Native: "gone-claude", Cwd: filepath.Join(removed, ".claude", "worktrees", "x")},
		{Native: "gone-codex", Cwd: filepath.Join(removed, ".codex", "worktrees", "x")},
	}, nil)
	f.app.readHistory(f.ctx)
	for native, want := range map[string]bool{
		"removed": true, "existing": false, "empty": false, "file": true,
		"claude": false, "codex": false, "gone-claude": true, "gone-codex": true,
	} {
		p := f.waitPast("gate:"+native, func(p *apppb.PastSession) bool { return p != nil })
		if p.GetGone() != want {
			t.Errorf("%s: gone %v, want %v", native, p.GetGone(), want)
		}
	}
}

func TestHistorySaysWhereEachSessionRan(t *testing.T) {
	f := newFixture(t)
	f.stop()
	root := t.TempDir()
	main := filepath.Join(root, "repo")
	wt := filepath.Join(root, "wt")
	if err := os.MkdirAll(filepath.Join(main, ".git", "worktrees", "wt"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(main, ".git", "worktrees", "wt")), 0o600); err != nil {
		t.Fatal(err)
	}
	f.app.Home = root
	f.agent.setHistory([]Past{{Native: "w", Cwd: wt}, {Native: "h", Cwd: root}, {Native: "m", Cwd: main}}, nil)
	f.app.readHistory(f.ctx)
	got := map[string]string{}
	for id, b := range f.rows(history) {
		p := &apppb.PastSession{}
		if err := proto.Unmarshal(b, p); err != nil {
			t.Fatal(err)
		}
		got[id] = fmt.Sprintf("%s %v", p.GetCheckout(), p.GetHome())
	}
	want := map[string]string{"gate:w": main + " false", "gate:h": " true", "gate:m": " false"}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: %q, want %q", id, got[id], w)
		}
	}
}

func TestAPastSessionOpenedToReadIsUnlistedUntilATurn(t *testing.T) {
	f := newFixture(t)
	withPast(f)
	f.waitPast("gate:old", func(p *apppb.PastSession) bool { return p != nil })
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, View: true})
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: sid, From: "gate:old", Fork: true, View: true})
	f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old", View: true})
	if s := f.session(sid); !s.GetUnlisted() {
		t.Fatalf("listed: %v", s)
	}
	f.must("session.send", send("go on"))
	if s := f.session(sid); s.GetUnlisted() {
		t.Fatalf("unlisted after a message: %v", s)
	}
}

func TestArchivedScratchSessionAppearsInHomeHistory(t *testing.T) {
	f := newScratchFixture(t, t.TempDir())
	f.agent.bind = true
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid})
	f.must("session.send", send("one"))
	f.started("one")
	f.agent.release <- nil
	f.waitIdle(sid)
	s := f.session(sid)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	f.agent.setHistory([]Past{{Native: s.GetNative(), Cwd: s.GetCwd()}, {Native: "unbound", Cwd: s.GetCwd()}}, nil)
	f.must("project.refreshHistory", &apppb.RefreshHistory{})
	p := f.waitPast("gate:"+s.GetNative(), func(p *apppb.PastSession) bool { return p.GetSession() == sid })
	if !p.GetHome() {
		t.Fatal("archived scratch session missing from home history")
	}
	unbound := f.waitPast("gate:unbound", func(p *apppb.PastSession) bool { return p != nil })
	if !unbound.GetHome() {
		t.Fatal("unbound scratch session missing from home history")
	}
}

func TestTerminalHistoryIncludesNativeDiscovery(t *testing.T) {
	savedDir := realDir(t.TempDir())
	g := new(gate)
	a := New(Offered{ID: "terminal", Name: "Terminal", Agent: &nativeTestAgent{gate: g}})
	srv := openState(a, memStore())
	if err := srv.Update(t.Context(), func(tx state.Tx) error {
		return tx.Put(sessions, sidA, mustMarshal(&apppb.Session{Id: sidA, Agent: "terminal", Native: "saved", Title: "Saved", Cwd: savedDir, Branch: "saved-branch"}))
	}); err != nil {
		t.Fatal(err)
	}
	g.setHistory([]Past{{Native: "external", Title: "External"}, {Native: "saved", Title: "Native title", Updated: time.UnixMilli(3000)}}, nil)
	a.readHistory(t.Context())
	for _, id := range []string{"saved", "external"} {
		if _, ok, err := srv.Get(t.Context(), history, "terminal:"+id); err != nil || !ok {
			t.Fatalf("missing %s: %v", id, err)
		}
	}
	var saved apppb.PastSession
	row, _, err := srv.Get(t.Context(), history, "terminal:saved")
	if err != nil || proto.Unmarshal(row.Data, &saved) != nil || saved.GetUpdatedMs() != 3000 || saved.GetTitle() != "Saved" || saved.GetCwd() != savedDir || saved.GetBranch() != "saved-branch" {
		t.Fatalf("merged metadata: %v %v", &saved, err)
	}
	if err := srv.Update(t.Context(), func(tx state.Tx) error {
		return tx.Put(sessions, sidB, mustMarshal(&apppb.Session{Id: sidB, Agent: "terminal", Native: "new-saved", Title: "New"}))
	}); err != nil {
		t.Fatal(err)
	}
	g.setHistory(nil, errors.New("CLI unavailable"))
	a.readHistory(t.Context())
	if _, ok, err := srv.Get(t.Context(), history, "terminal:new-saved"); err != nil || !ok {
		t.Fatalf("failed CLI hid durable history: %v", err)
	}
	if _, ok, err := srv.Get(t.Context(), history, "terminal:external"); err != nil || !ok {
		t.Fatalf("failed listing removed history: %v", err)
	}
}

func TestTerminalHistoryRecoversMetadataOutsideSavedLimit(t *testing.T) {
	g := new(gate)
	a := New(Offered{ID: "terminal", Name: "Terminal", Agent: &nativeTestAgent{gate: g}})
	srv := openState(a, memStore())
	dir := realDir(t.TempDir())
	if err := srv.Update(t.Context(), func(tx state.Tx) error {
		for i := range maxHistory + 1 {
			s := &apppb.Session{Id: fmt.Sprintf("saved-%d", i), Agent: "terminal", Native: fmt.Sprintf("native-%d", i), Cwd: dir, Title: "Saved title", Branch: "saved-branch", CreatedMs: int64(i + 1), Unlisted: true}
			if err := tx.Put(sessions, s.Id, mustMarshal(s)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	g.setHistory([]Past{{Native: "native-0", Title: "Native title", Updated: time.UnixMilli(1000)}}, nil)
	a.readHistory(t.Context())
	row, ok, err := srv.Get(t.Context(), history, "terminal:native-0")
	var p apppb.PastSession
	if err != nil || !ok || proto.Unmarshal(row.Data, &p) != nil || p.GetCwd() != dir || p.GetTitle() != "Saved title" || p.GetBranch() != "saved-branch" || p.GetUpdatedMs() != 1000 {
		t.Fatalf("metadata: %v %v", &p, err)
	}
}
