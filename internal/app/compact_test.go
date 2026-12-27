package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type compactGate struct {
	*gate
	calls atomic.Int64
}

func (g *compactGate) Compact(ctx context.Context, s SessionRef, out Output) error {
	g.calls.Add(1)
	if err := out.Applied(); err != nil {
		return err
	}
	it := &apppb.Item{Id: "c", Kind: &apppb.Item_Compaction{Compaction: &apppb.Compaction{Summary: "summary"}}}
	if err := out.Live(Live{Item: it}); err != nil {
		return err
	}
	g.started <- "compact"
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-g.release:
		if err != nil {
			return err
		}
		return g.write(s, "compaction", "c", "summary")
	}
}

func (g *compactGate) Project(line []byte) ([]*apppb.Item, error) {
	if f := strings.SplitN(string(line), "\t", 3); len(f) == 3 && f[0] == "compaction" {
		return []*apppb.Item{{Id: f[1], Kind: &apppb.Item_Compaction{Compaction: &apppb.Compaction{Summary: f[2]}}}}, nil
	}
	return g.gate.Project(line)
}

func newCompactFixture(t *testing.T) (*fixture, *compactGate) {
	t.Helper()
	var g *compactGate
	f := newFixtureWith(t, func(base *gate) Agent {
		g = &compactGate{gate: base}
		return g
	})
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	return f, g
}

func setCompactSession(f *fixture, change func(*apppb.Session)) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		change(s)
		return saveSession(tx, s)
	}); err != nil {
		f.t.Fatal(err)
	}
}

func readOne(f *fixture, before string) *apppb.SessionRead {
	f.t.Helper()
	req := &apppb.ReadSession{Id: sid, Limit: 1, Before: before}
	b, err := (sessionReader{f.app}).Query(f.ctx, keywire.Peer{}, mustMarshal(req))
	if err != nil {
		f.t.Fatal(err)
	}
	var page apppb.SessionRead
	if err := proto.Unmarshal(b, &page); err != nil {
		f.t.Fatal(err)
	}
	return &page
}

func TestReadFailureAfterRetryDropped(t *testing.T) {
	f, _ := recoveryFixture(t, errors.New("503 Service Unavailable"), 1)
	f.must("session.send", send("pending"))
	f.waitIdle(sid)
	if f.session(sid).Retry == nil || len(readOne(f, "").Turns) != 0 {
		t.Fatal("expected a pending retry without a terminal notice")
	}
	f.must("session.retry", &apppb.RetrySession{SessionId: sid, Drop: true})
	if page := readOne(f, ""); len(page.Turns) != 1 || page.Turns[0].Role != "notice" {
		t.Fatalf("dropped retry hid the failure: %v", page)
	}
}

func TestReadRetryWaitingForSlot(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent {
		return recoveringGate{g, new(atomic.Int32), errors.New("503 Service Unavailable"), 1}
	}, func(a *App) { a.SessionLimits.MaxActive = 1 })
	create(f)
	f.must("session.create", &apppb.CreateSession{Id: sidB, Agent: "gate", Cwd: t.TempDir()})
	f.send(sid, "pending")
	f.waitIdle(sid)
	f.send(sidB, "occupy slot")
	f.started("occupy slot")
	f.must("session.retry", &apppb.RetrySession{SessionId: sid})
	f.eventually("retry queued for a slot", func() bool {
		return f.queueIndex(sid).WaitingForSlot && f.session(sid).Retry == nil
	})
	q := f.queue(sid)
	if len(q) != 1 || q[0].Retry == 0 || len(readOne(f, "").Turns) != 0 {
		t.Fatalf("queued retry reported as terminal: %v", q)
	}
	f.send(sid, "unrelated")
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: q[0].Id})
	if page := readOne(f, ""); len(page.Turns) != 1 || page.Turns[0].Role != "notice" {
		t.Fatalf("ordinary queued message hid the failure: %v", page)
	}
}

func TestReadColdFailureAfterCompaction(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.compact", compactNow())
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	f.stop()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		f.app.transcripts.forget(sid)
		return f.app.failStarting(tx, s, &apppb.QueuedMessage{Text: "pending"}, "private failure")
	}); err != nil {
		t.Fatal(err)
	}
	if len(f.turn(2).GetEpoch()) != 0 {
		t.Fatal("expected an unindexed transcript")
	}
	page := readOne(f, "")
	if len(page.Turns) != 1 || page.Turns[0].Role != "notice" || strings.Contains(page.Turns[0].Text, "private failure") || page.Before == "" {
		t.Fatalf("missing or unsafe failure notice: %v", page)
	}
	if prev := readOne(f, page.Before); len(prev.Turns) != 1 || prev.Turns[0].Role != "compaction" {
		t.Fatalf("missing prior compaction: %v", prev)
	}
	// An external exchange changes the native log without a Node turn.
	setCompactSession(f, func(s *apppb.Session) { s.Elsewhere = &apppb.Elsewhere{Busy: true} })
	ref := SessionRef{ID: sid, Native: f.session(sid).Native}
	if err := g.write(ref, "user", "outside", "question"); err != nil {
		t.Fatal(err)
	}
	if err := g.write(ref, "agent", "reply", "external answer"); err != nil {
		t.Fatal(err)
	}
	setCompactSession(f, func(s *apppb.Session) { s.Elsewhere = nil })
	f.app.transcripts.forget(sid)
	if latest := readOne(f, ""); len(latest.Turns) != 1 || latest.Turns[0].Text != "external answer" {
		t.Fatalf("old failure hid an external reply: %v", latest)
	}
}

func TestPendingMessageAfterPromotedCompaction(t *testing.T) {
	// A status code in a path is not a transient service failure.
	for _, name := range []string{"available", "missing", "missing-503"} {
		t.Run(name, func(t *testing.T) {
			missing := name != "available"
			f, g := newCompactFixture(t)
			f.must("session.send", send("working"))
			f.started("working")
			f.must("session.send", send("pending"))
			f.must("session.compact", urgentCompact())
			g.release <- nil
			f.started("compact")
			if missing {
				setCompactSession(f, func(s *apppb.Session) { s.Cwd = filepath.Join(s.Cwd, name) })
			}
			g.release <- nil
			if !missing {
				f.started("pending")
				g.release <- nil
			}
			f.waitIdle(sid)
			if f.session(sid).Turns != 3 || f.turn(3).GetPrompt() != "pending" || len(f.queue(sid)) != 0 {
				t.Fatalf("pending message was not dispatched once: %v", f.turn(3))
			}
			if !missing {
				if f.turn(3).GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
					t.Fatal(f.turn(3))
				}
				return
			}
			if s := f.session(sid); s.Retry != nil || s.LastTurn.GetContinued() {
				t.Errorf("missing folder scheduled a retry: %v", s.Retry)
			}
			page := readOne(f, "")
			if len(page.Turns) != 1 || page.Before == "" {
				t.Fatalf("missing failure or cursor: %v", page)
			}
			last := page.Turns[0]
			if last.Role != "notice" || !strings.Contains(last.Text, "folder") || strings.Contains(last.Text, f.session(sid).Cwd) {
				t.Fatal(last)
			}
			if prev := readOne(f, page.Before); len(prev.Turns) != 1 || prev.Turns[0].Role != "compaction" {
				t.Fatal("failure hid the preceding compaction")
			}
		})
	}
}

func TestCompactionRunsAsATurn(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.compact", &apppb.CompactSession{SessionId: sid})
	f.started("compact")
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING || f.starting(sid) != nil {
		t.Fatalf("running session %v", s)
	}
	if len(f.live(sid)) != 1 || f.turn(1).GetStartedMs() == 0 || !f.turn(1).GetCompaction() {
		t.Fatal("compaction has no live item or turn record marked as one")
	}
	g.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); f.starting(sid).GetCommand().GetCompact() != nil || s.GetTurns() != 1 || f.lastTurn(sid) != "TURN_STATUS_COMPLETED" {
		t.Fatalf("session %v", s)
	}
	if r := f.turn(1); span(r) != "0-1:TURN_STATUS_COMPLETED" || r.GetEndedMs() == 0 {
		t.Fatalf("turn %v", r)
	}
	page, err := f.app.transcripts.ReadLog(f.ctx, keywire.Peer{}, transcript(sid), 0, 100, 1<<20)
	if err != nil || len(page.Entries) != 1 {
		t.Fatalf("history %v, %v", page, err)
	}
	it := &apppb.Item{}
	if err := proto.Unmarshal(page.Entries[0], it); err != nil || it.GetCompaction().GetSummary() != "summary" {
		t.Fatalf("compaction item %v, %v", it, err)
	}
	equal(t, f.live(sid))
}

func TestCompactionRejections(t *testing.T) {
	for _, tc := range []struct {
		name, code, message string
		change              func(*apppb.Session)
	}{
		{"empty", "invalid", "nothing to compact", func(s *apppb.Session) { s.Native = "" }},
		{"empty while running", "invalid", "nothing to compact", func(s *apppb.Session) {
			s.Native, s.State = "", apppb.SessionState_SESSION_STATE_RUNNING
		}},
		{"external session", "elsewhere", "", func(s *apppb.Session) { s.Elsewhere = &apppb.Elsewhere{} }},
		{"missing agent", "unavailable", "", func(s *apppb.Session) { s.Agent = "gone" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newCompactFixture(t)
			f.stop()
			setCompactSession(f, tc.change)
			before := f.session(sid)
			var r *state.Rejection
			if err := f.do("session.compact", &apppb.CompactSession{SessionId: sid}); !errors.As(err, &r) || r.Code != tc.code || tc.message != "" && r.Message != tc.message {
				t.Fatalf("rejection %v", err)
			}
			if !proto.Equal(before, f.session(sid)) {
				t.Fatal("rejected compaction changed session")
			}
		})
	}
	full, _ := newCompactFixture(t)
	full.stop()
	setCompactSession(full, func(s *apppb.Session) { s.State = apppb.SessionState_SESSION_STATE_RUNNING })
	if err := full.srv.Update(full.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		for range testQueueRoom.entries {
			if err == nil {
				err = q.add(&apppb.QueuedMessage{Text: "queued"}, false, false, testQueueRoom)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	full.reject("busy", "session.compact", &apppb.CompactSession{SessionId: sid})
	if len(full.queue(sid)) != testQueueRoom.entries {
		t.Fatal("rejected compaction changed the queue")
	}
	f := newFixture(t)
	f.reject("not_found", "session.compact", &apppb.CompactSession{SessionId: sid})
	create(f)
	f.reject("unsupported", "session.compact", &apppb.CompactSession{SessionId: sid})
}

func TestCompactionAcceptsAFork(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.stop()
	setCompactSession(f, func(s *apppb.Session) { s.Native, s.ForkFrom = "", "original" })
	f.must("session.compact", &apppb.CompactSession{SessionId: sid})
	if s := f.session(sid); f.starting(sid).GetCommand().GetCompact() == nil || s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING {
		t.Fatalf("pending compaction %v", s)
	}
}

func TestCancelRunningCompaction(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.must("session.compact", &apppb.CompactSession{SessionId: sid})
	f.started("compact")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if s := f.session(sid); f.starting(sid) != nil || f.lastTurn(sid) != "TURN_STATUS_CANCELLED" || f.turn(1).GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_CANCELLED {
		t.Fatalf("cancelled session %v", s)
	}
	equal(t, f.live(sid))
	equal(t, f.items(sid))
}

func TestCancelCompactionBeforeHandover(t *testing.T) {
	f, g := newCompactFixture(t)
	f.stop()
	f.must("session.compact", &apppb.CompactSession{SessionId: sid})
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || f.starting(sid) != nil || f.lastTurn(sid) != "TURN_STATUS_CANCELLED" {
		t.Fatalf("cancelled session %v", s)
	}
	f.start()
	f.must("session.send", send("next"))
	f.started("next")
	if g.calls.Load() != 0 || f.session(sid).GetTurns() != 1 {
		t.Fatal("cancelled compaction reached agent")
	}
}

func TestMessageQueuedDuringCompactionRunsAfterIt(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.compact", &apppb.CompactSession{SessionId: sid})
	f.started("compact")
	f.must("session.send", send("next"))
	if q := queueOf(f.queue(sid)); q != "next" {
		t.Fatalf("queue %q", q)
	}
	g.release <- nil
	f.started("next")
	if s := f.session(sid); len(f.queue(sid)) != 0 || f.starting(sid).GetCommand().GetCompact() != nil || s.GetTurns() != 2 {
		t.Fatalf("next turn %v", s)
	}
	g.release <- nil
	f.waitIdle(sid)
	if f.lastTurn(sid) != "TURN_STATUS_COMPLETED" || g.calls.Load() != 1 {
		t.Fatalf("session %v, compactions %d", f.session(sid), g.calls.Load())
	}
}

func TestSilentCompactionIsStopped(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.app.stall = 30 * time.Millisecond
	f.must("session.compact", &apppb.CompactSession{SessionId: sid})
	f.started("compact")
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_FAILED"+stalledMessage(30*time.Millisecond) {
		t.Fatalf("last turn %s", got)
	}
	equal(t, f.live(sid))
}

func TestASentCompactionIsNotSilentlyCoalesced(t *testing.T) {
	f, _ := newCompactFixture(t)
	f.stop()
	setCompactSession(f, func(s *apppb.Session) { s.State = apppb.SessionState_SESSION_STATE_RUNNING })
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "/compact", SentId: sentFirst})
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "/compact", SentId: sentNext})
	// Neither delivery receipt can be consumed by a later command.
	f.must("session.compact", &apppb.CompactSession{SessionId: sid})
	if q := f.queue(sid); len(q) != 3 || q[1].SentId != sentNext || q[0].GetSentId() != sentFirst {
		t.Fatalf("compaction queue %v", q)
	}
}

type stalledCompact struct {
	*gate
	shutdown chan struct{}
}

func (g *stalledCompact) BeginShutdown() func() {
	close(g.shutdown)
	return func() {}
}

func (g *stalledCompact) Compact(ctx context.Context, _ SessionRef, out Output) error {
	out.Submitted()
	g.started <- "compact"
	<-ctx.Done()
	g.started <- "cancelled"
	select {
	case <-g.shutdown:
	case <-time.After(5 * time.Second):
		g.started <- "timed out"
		return ctx.Err()
	}
	g.started <- "shutdown"
	return ctx.Err()
}

func TestRestartWhileCancelledCompactionIsStuck(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent {
		return &stalledCompact{g, make(chan struct{})}
	})
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	f.must("session.compact", compactNow())
	f.started("compact")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.started("cancelled")
	f.stopWith(ErrDetached)
	f.started("shutdown")
}
