package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestATurnStoppedAtAPlanLimitGoesOnAtItsResetOnlyWhenAsked(t *testing.T) {
	f, c := newMessagingFixture(t, func(a *App) { a.limitSlack = 0 })
	c.limitAll.Store(true)
	f.send(sidB, "start")
	f.waitIdle(sidB)
	s := f.session(sidB)
	if o := s.GetLastTurn(); o.GetCode() != limitReached || o.GetLimitResetMs() <= time.Now().UnixMilli() || s.GetRetry() != nil {
		t.Fatalf("stopped at the limit: %v, retry %v", o, s.GetRetry())
	}

	f.reject("invalid", "session.resumeAtReset", &apppb.ResumeAtReset{SessionId: sidB, Text: " "})
	const goOn = "从中断的地方继续。"
	// An account that lets the Node start no turn of its own refuses the
	// resume when asked, not once the limit resets.
	f.restrict(apppb.AgentUse_AGENT_USE_PERSON)
	f.reject("forbidden", "session.resumeAtReset", &apppb.ResumeAtReset{SessionId: sidB, Text: goOn})
	if r := f.session(sidB).GetRetry(); r != nil {
		t.Fatalf("waiting despite the refusal: %v", r)
	}
	f.restrict(apppb.AgentUse_AGENT_USE_PERSON, apppb.AgentUse_AGENT_USE_SCHEDULED)
	c.limitAll.Store(false)
	f.must("session.resumeAtReset", &apppb.ResumeAtReset{SessionId: sidB, Text: goOn})
	if r := f.session(sidB).GetRetry(); !r.GetLimit() || r.GetAtMs() <= time.Now().UnixMilli() {
		t.Fatalf("not waiting for the reset: %v", r)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !slices.ContainsFunc(f.items(sidB), func(i string) bool { return strings.Contains(i, "You said: "+goOn) }) {
		if time.Now().After(deadline) {
			t.Fatalf("did not go on in the user's words: %v", f.items(sidB))
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.waitIdle(sidB)

	// Nothing to go on with once a turn completed.
	f.reject("not_limited", "session.resumeAtReset", &apppb.ResumeAtReset{SessionId: sidB, Text: goOn})
}

// The turn going on after a reset spends no attempt: one failing for a
// passing reason is still resumed.
func TestATurnGoingOnAfterAResetIsStillResumed(t *testing.T) {
	f, c := newMessagingFixture(t, func(a *App) {
		a.limitSlack = 0
		a.retryDelays = []time.Duration{time.Millisecond}
	})
	c.limitAll.Store(true)
	f.send(sidB, "start")
	f.waitIdle(sidB)
	c.limitAll.Store(false)
	f.must("session.resumeAtReset", &apppb.ResumeAtReset{SessionId: sidB, Text: "fail once"})
	deadline := time.Now().Add(4 * time.Second)
	for !slices.ContainsFunc(f.items(sidB), func(i string) bool { return strings.HasPrefix(i, "agent:You said: <vandra-retry") }) {
		if time.Now().After(deadline) {
			t.Fatalf("not resumed after a passing failure: %v, last turn %v", f.items(sidB), f.session(sidB).GetLastTurn())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
