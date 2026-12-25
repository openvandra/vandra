package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// failEndStore rejects the first commit containing a turn's end, after
// the callback ran, as a store whose write deadline expired would.
type failEndStore struct {
	state.FeedStore
	failed atomic.Bool
}

func (s *failEndStore) Update(ctx context.Context, fn func(state.StoreTx) error) error {
	return s.FeedStore.Update(ctx, func(tx state.StoreTx) error {
		if err := fn(tx); err != nil {
			return err
		}
		row, ok, err := tx.Get(turnsOf(sid), turnID(1))
		if err != nil || !ok {
			return err
		}
		var r apppb.Turn
		if err := proto.Unmarshal(row.Data, &r); err != nil {
			return err
		}
		if r.GetEndedMs() != 0 && s.failed.CompareAndSwap(false, true) {
			return context.DeadlineExceeded
		}
		return nil
	})
}

func TestAFailedEndCommitIsRetriedAfterStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	store := memStore()
	failing := &failEndStore{FeedStore: store}
	g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1)}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: g})
	srv := openState(a, failing)
	f := &fixture{t: t, ctx: ctx, store: store, srv: srv, app: a, agent: g}
	f.start()
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if !failing.failed.Load() {
		t.Fatal("end commit was not rejected")
	}
	if err := srv.Update(ctx, func(tx state.Tx) error {
		r, ok, err := loadTurn(tx, sid, turnID(1))
		if err != nil {
			return err
		}
		if !ok || r.GetEndedMs() == 0 || r.GetOutcome() == nil {
			t.Fatalf("turn end was lost: %v", r)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// liveAtEndStore notes what is live the moment a turn's end has committed,
// before the turn's own goroutine goes on.
type liveAtEndStore struct {
	state.FeedStore
	live func() []*apppb.Item
	seen chan []*apppb.Item
}

func (s *liveAtEndStore) Update(ctx context.Context, fn func(state.StoreTx) error) error {
	ended := false
	err := s.FeedStore.Update(ctx, func(tx state.StoreTx) error {
		if err := fn(tx); err != nil {
			return err
		}
		row, ok, err := tx.Get(turnsOf(sid), turnID(1))
		if err != nil || !ok {
			return err
		}
		var r apppb.Turn
		if err := proto.Unmarshal(row.Data, &r); err != nil {
			return err
		}
		ended = r.GetEndedMs() != 0
		return nil
	})
	if err == nil && ended {
		select {
		case s.seen <- s.live():
		default:
		}
	}
	return err
}

func TestNothingIsLiveOnceATurnsEndCommits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	store := memStore()
	g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1)}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: g})
	watched := &liveAtEndStore{FeedStore: store, live: func() []*apppb.Item { return a.liveLogs.held(sid) }, seen: make(chan []*apppb.Item, 1)}
	srv := openState(a, watched)
	f := &fixture{t: t, ctx: ctx, store: store, srv: srv, app: a, agent: g}
	f.start()
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	for len(a.liveLogs.held(sid)) == 0 {
		if ctx.Err() != nil {
			t.Fatal("the turn showed nothing live")
		}
		time.Sleep(time.Millisecond)
	}
	g.release <- errors.New("boom")
	select {
	case live := <-watched.seen:
		if len(live) != 0 {
			t.Fatalf("the session is idle with %v still live", live)
		}
	case <-ctx.Done():
		t.Fatal("the turn never ended")
	}
}

// slowEndTranscript models a transcript reader that takes all the final
// read's budget, without a large fixture or a real agent.
type slowEndTranscript struct {
	*gate
	ended    atomic.Bool
	timedOut atomic.Bool
}

func (g *slowEndTranscript) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	err := g.gate.Turn(ctx, s, p, out)
	g.ended.Store(true)
	return err
}

func (g *slowEndTranscript) ReadLines(r LineRange, project bool, m Meter) ([]LineRead, error) {
	return readRange(g.gate, r, project, m)
}

func (g *slowEndTranscript) StreamLines(ctx context.Context, r LineRange, project bool, m Meter, each func([]LineRead) error) error {
	// Only the turn's final read, bounded by endTimeout, is slow: another
	// reader blocked here would hold the transcript's lock as no real read
	// of a file does.
	if d, ok := ctx.Deadline(); g.ended.Load() && ok && time.Until(d) <= endTimeout {
		<-ctx.Done()
		g.timedOut.Store(true)
		return ctx.Err()
	}
	return streamRange(ctx, g.gate, r, project, m, each)
}

func TestTranscriptReadTimeoutDoesNotLoseTheTurnEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	store := memStore()
	g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1)}
	slow := &slowEndTranscript{gate: g}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: slow})
	srv := openState(a, store)
	f := &fixture{t: t, ctx: ctx, store: store, srv: srv, app: a, agent: g}
	f.start()
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	g.release <- nil
	f.waitIdle(sid)
	if !slow.timedOut.Load() {
		t.Fatal("final transcript read did not time out")
	}
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("turn outcome: %s", got)
	}
}

// finishAfterStop finishes the first turn normally after cancellation,
// as an agent that has already produced its final answer may do.
type finishAfterStop struct{ *gate }

func (g *finishAfterStop) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	if p.Text != "hello" {
		return g.gate.Turn(ctx, s, p, out)
	}
	out.Submitted()
	if err := out.Applied(); err != nil {
		return err
	}
	if err := g.write(s, "user", "first-user", p.Text); err != nil {
		return err
	}
	g.started <- p.Text
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	// The command records the stop before the worker cancels the turn.
	select {
	case <-ctx.Done():
	case <-timer.C:
		return context.DeadlineExceeded
	}
	select {
	case err := <-g.release:
		if err != nil {
			return err
		}
		return g.write(s, "agent", "first-answer", "done")
	case <-timer.C:
		return context.DeadlineExceeded
	}
}

func TestAQueuedMessageWaitsAfterAStoppedTurnsEndCommitIsRetried(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	store := memStore()
	failing := &failEndStore{FeedStore: store}
	g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1)}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: &finishAfterStop{gate: g}})
	srv := openState(a, failing)
	f := &fixture{t: t, ctx: ctx, store: store, srv: srv, app: a, agent: g}
	f.start()
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.must("session.send", send("next"))
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_CANCELLING {
		t.Fatalf("session before the agent finishes: %v", s)
	}
	g.release <- nil
	f.waitIdle(sid)
	if got := queueOf(f.queue(sid)); got != "next" || f.lastTurn(sid) != "TURN_STATUS_COMPLETED" {
		t.Fatalf("queue %q after %s", got, f.lastTurn(sid))
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].Id, Run: true})
	f.started("next")
	if !failing.failed.Load() {
		t.Fatal("end commit was not rejected")
	}
	g.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); s.GetTurns() != 2 || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("queued turn did not finish: %v", s)
	}
}

// Expire the decision after Sticky's previous upstream has been staged.
type rollbackRouteStore struct {
	state.FeedStore
	failed atomic.Bool
}

func (s *rollbackRouteStore) Update(ctx context.Context, fn func(state.StoreTx) error) error {
	return s.FeedStore.Update(ctx, func(tx state.StoreTx) error {
		if err := fn(tx); err != nil {
			return err
		}
		row, ok, err := tx.Get(turnsOf(sid), turnID(2))
		if err != nil || !ok {
			return err
		}
		var record apppb.Turn
		if err := proto.Unmarshal(row.Data, &record); err != nil {
			return err
		}
		if record.GetVia().GetNode() == (keywire.NodeID{}).String() && s.failed.CompareAndSwap(false, true) {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})
}

func TestRouterRollbackKeepsManualFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store := memStore()
	failing := &rollbackRouteStore{FeedStore: store}
	g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1)}
	a := New(Offered{ID: "gate", Name: "Gate", Agent: g}, Offered{ID: "bridge", Name: "Bridge", Agent: &caller{gate: g}})
	f := &fixture{t: t, ctx: ctx, store: store, srv: openState(a, failing), app: a, agent: g}
	f.start()
	create(f)
	for _, node := range []string{(keywire.NodeID{}).String(), "manual"} {
		if node == "manual" {
			f.must("session.update", &apppb.UpdateSession{SessionId: sid, Router: proto.String("sticky")})
		}
		f.must("session.send", send(node))
		f.started(node)
		pick := &apppb.Provider{Node: node, Engine: "bridge"}
		selected, err := a.routeBridge(f.ctx, pick, sid, &apppb.BridgeTurn{})
		if err != nil || selected == nil || selected.provider.Node != node {
			t.Fatalf("selection: %+v %v", selected, err)
		}
		g.release <- nil
		f.waitIdle(sid)
	}
	via := f.turnAt(sid, turnID(2)).GetVia()
	if !failing.failed.Load() || via.GetNode() != "manual" || via.GetRouter() != "sticky" || via.GetFallback() != context.DeadlineExceeded.Error() {
		t.Fatalf("rolled back %v, saved %v", failing.failed.Load(), via)
	}
	stats := loadedPlugins(t, f).stats.get("sticky").proto("sticky")
	if stats.Calls != 1 || stats.Fallbacks != 1 || stats.Timeouts != 1 {
		t.Fatal(stats)
	}
}
