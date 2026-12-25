package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// carryOn is the gate as an agent whose turns outlive the Node: a turn
// left by a stopping Node is followed again by the next, which tells it
// as "reattached" and then waits to be released, or finds none running
// if gone is set.
type carryOn struct {
	*gate
	gone bool
	// turn is the Turn of the SessionRef Reattach got last.
	turn string
}

func (c *carryOn) Reattach(ctx context.Context, s SessionRef, out Output) error {
	c.turn = s.Turn
	if c.gone {
		return ErrNoTurn
	}
	c.started <- "reattached"
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-c.release:
		if err != nil {
			return err
		}
		return c.write(s, "agent", "r1", "hi")
	}
}

// restart starts another App on the same state, as a Node starting again.
func (f *fixture) restart() {
	f.app = New(f.offered)
	f.srv = openState(f.app, f.store)
	f.start()
}

func (f *fixture) turnRecord(id string) *apppb.Turn {
	f.t.Helper()
	var r *apppb.Turn
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		r, _, err = loadTurn(tx, id, turnID(s.GetTurns()))
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return r
}

func TestARestartLeavesTheTurnToTheNextNode(t *testing.T) {
	c := &carryOn{}
	f := newFixtureWith(t, func(g *gate) Agent { c.gate = g; return c })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.stopWith(ErrDetached)
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING || s.GetLastTurn() != nil {
		t.Fatalf("left %v, last turn %v", s.GetState(), s.GetLastTurn())
	}
	if r := f.turnRecord(sid); r.GetOutcome() != nil {
		t.Fatalf("the turn was ended: %v", r.GetOutcome())
	}

	f.restart()
	f.started("reattached")
	if want := turnName(sid, turnID(1)); c.turn != want {
		t.Fatalf("followed turn %q, not %q", c.turn, want)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("last turn %s", got)
	}
	if r := f.turnRecord(sid); r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || r.GetPrompt() != "hello" {
		t.Fatalf("record %v", r)
	}
}

func TestATurnTheAgentNoLongerRunsIsInterrupted(t *testing.T) {
	c := &carryOn{}
	f := newFixtureWith(t, func(g *gate) Agent { c.gate = g; return c })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.stopWith(ErrDetached)
	c.gone = true
	f.restart()
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_INTERRUPTED" {
		t.Fatalf("last turn %s", got)
	}
}

func TestStoppingForGoodInterruptsEvenTurnsThatCouldCarryOn(t *testing.T) {
	c := &carryOn{}
	f := newFixtureWith(t, func(g *gate) Agent { c.gate = g; return c })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.stop()
	if got := f.lastTurn(sid); got != "TURN_STATUS_INTERRUPTED" {
		t.Fatalf("last turn %s", got)
	}
}

func TestAReattachedTurnBeingCancelledIsCancelled(t *testing.T) {
	c := &carryOn{}
	f := newFixtureWith(t, func(g *gate) Agent { c.gate = g; return c })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.stopWith(ErrDetached)
	// Cancelled while no Node ran the turn, as when the cancel came just
	// as the Node stopped.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.State = apppb.SessionState_SESSION_STATE_CANCELLING
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.restart()
	f.started("reattached")
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_CANCELLED" {
		t.Fatalf("last turn %s", got)
	}
}

// A Node that stopped without ending its turns, as one that crashed, has
// them ended or followed when the next starts, with nothing touching them.
func TestTurnsLeftRunningAreLookedAtOnStarting(t *testing.T) {
	f := newFixture(t)
	create(f)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.State = apppb.SessionState_SESSION_STATE_RUNNING
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_INTERRUPTED" {
		t.Fatalf("last turn %s", got)
	}
}

// askAgain asks one request by its own name, "q1", in a turn and again
// when the next Node follows that turn.
type askAgain struct{ *gate }

func (a askAgain) ask(ctx context.Context, s SessionRef, out Output) error {
	r := permission("ls")
	r.Id = "q1"
	ans, err := out.Ask(ctx, r)
	if err != nil {
		return err
	}
	return a.write(s, "agent", "r1", "answer:"+ans.Option)
}

func (a askAgain) Turn(ctx context.Context, s SessionRef, _ Prompt, out Output) error {
	a.started <- "asking"
	return a.ask(ctx, s, out)
}

func (a askAgain) Reattach(ctx context.Context, s SessionRef, out Output) error {
	return a.ask(ctx, s, out)
}

// An answer given to the request the last Node showed, as one sent while
// the page reconnects, reaches the same request asked again.
func TestARequestAskedAgainIsTheSameRequest(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return askAgain{g} })
	create(f)
	f.must("session.send", send("hello"))
	f.started("asking")
	before := f.pending().GetId()
	f.stopWith(ErrDetached)
	f.restart()
	if after := f.pending().GetId(); after != before {
		t.Fatalf("asked again as %s, not %s", after, before)
	}
	f.must("request.answer", answer(before, "allow", ""))
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("last turn %s", got)
	}
}

// A Node that loses touch with an agent still running a turn follows it
// again, as after a restart, rather than end the turn; only so often.
func TestLosingTrackOfATurnFollowsItAgain(t *testing.T) {
	c := &carryOn{}
	f := newFixtureWith(t, func(g *gate) Agent { c.gate = g; return c })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	lost := fmt.Errorf("claude: lost the holder: %w", ErrLostTrack)
	f.agent.release <- lost
	f.started("reattached")
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
		t.Fatalf("last turn %s", got)
	}

	f.must("session.send", send("again"))
	f.started("again")
	f.agent.release <- lost
	for range maxRetracks {
		f.started("reattached")
		f.agent.release <- lost
	}
	f.waitIdle(sid)
	if got := f.lastTurn(sid); !strings.HasPrefix(got, "TURN_STATUS_FAILED") {
		t.Fatalf("last turn %s", got)
	}
}

// A turn the Node lost track of leaves what it showed live to the turn
// that follows it again, which lets go of it as it ends, even with
// nothing live of its own.
func TestATurnFollowedAgainLetsGoOfTheLiveLogItTookOver(t *testing.T) {
	c := &carryOn{}
	f := newFixtureWith(t, func(g *gate) Agent { c.gate = g; return c })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	ls := f.app.liveLogs
	for {
		ls.mu.Lock()
		shown := ls.logs[sid] != nil
		ls.mu.Unlock()
		if shown {
			break
		}
		if f.ctx.Err() != nil {
			t.Fatal("the turn showed nothing live")
		}
		time.Sleep(time.Millisecond)
	}
	c.gone = true
	f.agent.release <- fmt.Errorf("claude: lost the holder: %w", ErrLostTrack)
	f.waitIdle(sid)
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.logs[sid] != nil || ls.refused[sid] != nil {
		t.Fatalf("the session holds a log %v, refused %v", ls.logs[sid] != nil, ls.refused[sid] != nil)
	}
}

type resumableCompact struct{ *gate }

func (g resumableCompact) Compact(ctx context.Context, _ SessionRef, out Output) error {
	g.started <- "compact"
	<-ctx.Done()
	if err := out.(NativeTurnBinder).BindTurn("summary-turn"); err != nil {
		return err
	}
	return context.Cause(ctx)
}

func (g resumableCompact) Reattach(ctx context.Context, s SessionRef, out Output) error {
	g.started <- s.NativeTurn
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-g.release:
		return err
	}
}

func TestCompactionSurvivesNodeRestart(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return resumableCompact{g} })
	create(f)
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, usage, pastID("gate", "native"), &apppb.SessionUsage{Context: 732, ContextMs: time.Now().UnixMilli()})
	}); err != nil {
		t.Fatal(err)
	}
	f.must("session.compact", compactNow())
	f.started("compact")
	f.stopWith(ErrDetached)
	f.restart()
	f.started("summary-turn")
	f.agent.release <- nil
	f.waitIdle(sid)
	events, _ := f.feed(nil)
	count := 0
	for _, e := range events {
		if c := e.GetSessionCompacted(); c != nil {
			count++
			if c.GetTurn() != turnID(1) || c.GetBeforeTokens() != 732 || !c.GetReattached() {
				t.Fatalf("event: %v", c)
			}
		}
	}
	if count != 1 || f.session(sid).GetCompactedMs() == 0 || listSessions(t, f.app, 1).GetSessions()[0].ContextTokens != nil {
		t.Fatalf("events %d, session %v", count, f.session(sid))
	}
}
