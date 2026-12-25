package app

import (
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

// The sidebar lists conversations by when each last stopped: a turn that
// runs keeps it where it was, one that ends moves it up.
func TestATurnMarksWhenItsSessionLastStopped(t *testing.T) {
	f := newFixture(t)
	create(f)
	if got := f.session(sid).GetStoppedMs(); got != 0 {
		t.Fatalf("stopped before any turn: %d", got)
	}
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)
	first := f.session(sid).GetStoppedMs()
	if first < f.session(sid).GetActiveMs() {
		t.Fatalf("stopped %d before the turn started", first)
	}
	f.must("session.send", send("again"))
	f.started("again")
	if got := f.session(sid).GetStoppedMs(); got != first {
		t.Fatalf("stopped moved to %d while a turn runs", got)
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if got := f.session(sid).GetStoppedMs(); got < f.session(sid).GetActiveMs() {
		t.Fatalf("a cancelled turn did not mark it stopped: %d", got)
	}
}
