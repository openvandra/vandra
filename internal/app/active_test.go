package app

import (
	"testing"
	"time"
)

// A conversation's latest turn is what keeps it in a project removed
// before it ran again.
func TestATurnMarksWhenItsSessionWasLastActive(t *testing.T) {
	f, _ := newMessagingFixture(t)
	if got := f.session(sidB).GetActiveMs(); got != 0 {
		t.Fatalf("active before any turn: %d", got)
	}
	before := time.Now().UnixMilli()
	got := f.call(sidA, "session_send", map[string]any{"to": f.app.sessionURI(sidB), "text": "fyi"})
	if got["status"] != "delivered" {
		t.Fatalf("send: %v", got)
	}
	f.waitIdle(sidB)
	if got := f.session(sidB).GetActiveMs(); got < before {
		t.Fatalf("active %d, turn started after %d", got, before)
	}
}
