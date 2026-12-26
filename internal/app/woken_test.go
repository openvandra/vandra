package app

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// wakes is the gate as an agent whose sessions begin turns on their own:
// wake begins one, which FollowWoken tells as "woken" and then waits to be
// released.
type wakes struct {
	*gate
	mu    sync.Mutex
	awake bool
	// only, when set, is the one session awake.
	only string
	// stuck fails following and leaves the agent awake.
	stuck bool
	woke  func(string)
}

func (w *wakes) Woken(woke func(string)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.woke = woke
}

func (w *wakes) Awake(s SessionRef) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.awake && (w.only == "" || s.ID == w.only)
}

func (w *wakes) FollowWoken(ctx context.Context, s SessionRef, out Output) error {
	w.mu.Lock()
	if w.stuck {
		w.mu.Unlock()
		return errors.New("lost the turn")
	}
	w.awake = false
	w.mu.Unlock()
	w.started <- "woken"
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-w.release:
		if err != nil {
			return err
		}
		return w.write(s, "agent", "w1", "news")
	}
}

// wake begins a turn once the App has asked to be told of them: it asks
// as it starts, not before New returns.
func (w *wakes) wake() {
	for {
		w.mu.Lock()
		woke := w.woke
		if woke != nil {
			w.awake = true
			w.mu.Unlock()
			woke(sid)
			return
		}
		w.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
}

// A turn the agent begins on its own runs the session as any other, with
// no prompt, from where the turn before ended, and what is sent meanwhile
// waits for it to end.
func TestATurnTheAgentBeginsIsFollowed(t *testing.T) {
	w := &wakes{}
	f := newFixtureWith(t, func(g *gate) Agent { w.gate = g; return w })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	// The news that wakes it, written before the Node sees it begin.
	if err := w.write(SessionRef{ID: sid}, "agent", "n1", "news"); err != nil {
		t.Fatal(err)
	}
	w.wake()
	f.started("woken")
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING || s.GetTurns() != 2 {
		t.Fatalf("session %v after %d turns", s.GetState(), s.GetTurns())
	}
	f.must("session.send", send("next"))
	f.agent.release <- nil
	f.started("next")
	f.agent.release <- nil
	f.waitIdle(sid)
	var before, r *apppb.Turn
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		var err error
		if before, _, err = loadTurn(tx, sid, turnID(1)); err != nil {
			return err
		}
		r, _, err = loadTurn(tx, sid, turnID(2))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if before.End == nil || r.GetStart() != before.GetEnd() || r.GetEnd() <= r.GetStart()+1 {
		t.Fatalf("woken turn spans %d to %d, after one ending at %d", r.GetStart(), r.GetEnd(), before.GetEnd())
	}
	if !r.GetWoken() || r.GetPrompt() != "" || r.GetUnrecorded() || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("record %v", r)
	}
}

// An agent still running in a folder since removed is followed, not
// failed: a failed woken turn leaves the agent awake, which would begin
// the same turn again without end.
func TestATurnTheAgentBeginsInAFolderGoneIsFollowed(t *testing.T) {
	w := &wakes{}
	f := newFixtureWith(t, func(g *gate) Agent { w.gate = g; return w })
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	if err := os.Remove(f.session(sid).GetCwd()); err != nil {
		t.Fatal(err)
	}
	w.wake()
	f.started("woken")
	f.agent.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); s.GetTurns() != 2 || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("session after %d turns, the last %v", s.GetTurns(), s.GetLastTurn())
	}
}

// A turn the agent began that fails without the agent ceasing to be
// awake is not begun again at once: that would fail it again without end.
func TestAFailedTurnTheAgentBeganIsNotBegunAgainAtOnce(t *testing.T) {
	w := &wakes{stuck: true}
	f := newFixtureWith(t, func(g *gate) Agent { w.gate = g; return w })
	create(f)
	w.wake()
	for f.session(sid).GetTurns() < 1 || f.session(sid).GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		if f.ctx.Err() != nil {
			t.Fatal("the woken turn did not end")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if n := f.session(sid).GetTurns(); n != 1 {
		t.Fatalf("the failed turn was begun %d times", n)
	}
}
