package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// newRetryFixture is a messaging fixture whose Node resumes a turn that
// failed for a passing reason after delay, up to three times.
func newRetryFixture(t *testing.T, delay time.Duration) (*fixture, *caller) {
	f, c := newMessagingFixture(t, func(a *App) {
		a.retryDelays = []time.Duration{delay, delay, delay}
	})
	c.partialFail = true
	return f, c
}

func (f *fixture) askB(text string, wait int) map[string]any {
	f.t.Helper()
	return f.call(sidA, "session_send", map[string]any{"reply": true, "to": f.app.sessionURI(sidB), "text": text, "wait_seconds": wait})
}

func TestATurnFailedForAPassingReasonGoesOnAndAnswers(t *testing.T) {
	f, _ := newRetryFixture(t, time.Millisecond)
	got := f.askB("fail once", 4)
	reply, _ := got["reply"].(string)
	if got["status"] != "replied" || !strings.Contains(reply, `<vandra-retry attempt="1" of="3">`) || !strings.Contains(reply, "503 Service Unavailable") {
		t.Fatalf("ask: %v", got)
	}
	if s := f.session(sidB); s.GetRetry() != nil {
		t.Fatalf("still to retry: %v", s.GetRetry())
	}
}

func TestAResumeGivesUpAfterItsAttemptsAndOnlyForPassingFailures(t *testing.T) {
	f, c := newRetryFixture(t, time.Millisecond)
	c.failAll.Store(true)
	got := f.askB("anything", 8)
	why, _ := got["error"].(string)
	if got["status"] != "failed" || !strings.Contains(why, "503 Service Unavailable") {
		t.Fatalf("ask: %v", got)
	}
	f.waitIdle(sidB)
	if n := strings.Count(strings.Join(f.items(sidB), "\n"), "<vandra-retry"); n != 3 {
		t.Fatalf("resumed %d times: %v", n, f.items(sidB))
	}
	c.failAll.Store(false)
	// A failure that will not pass is not resumed.
	got = f.askB("break", 4)
	if got["status"] != "failed" || f.session(sidB).GetRetry() != nil {
		t.Fatalf("ask: %v, retry %v", got, f.session(sidB).GetRetry())
	}
}

func TestAPendingResumeIsTheUsersToHurryDropOrTakeOver(t *testing.T) {
	f, c := newRetryFixture(t, time.Hour)
	pending := func(text string) {
		t.Helper()
		c.failAll.Store(true)
		if got := f.askB(text, 0); got["status"] != "working" {
			t.Fatalf("ask: %v", got)
		}
		f.waitIdle(sidB)
		c.failAll.Store(false)
		if len(f.session(sidB).GetRetry().GetMessages()) != 1 {
			t.Fatalf("no resume carrying the ask: %v", f.session(sidB))
		}
	}
	// An answer reaches A through the outbox, a moment later.
	settled := func(text string, want apppb.MessageStatus) {
		t.Helper()
		f.waitIdle(sidB)
		deadline := time.Now().Add(5 * time.Second)
		for askStatus(f, text) != want && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if s := f.session(sidB); s.GetRetry() != nil || askStatus(f, text) != want {
			t.Fatalf("retry %v, %q stands %v", s.GetRetry(), text, askStatus(f, text))
		}
	}

	// A message from the user takes it over: that turn answers the ask.
	pending("one")
	f.send(sidB, "go on, please")
	settled("one", apppb.MessageStatus_MESSAGE_STATUS_REPLIED)

	// Hurried, it resumes now.
	pending("two")
	f.must("session.retry", &apppb.RetrySession{SessionId: sidB})
	settled("two", apppb.MessageStatus_MESSAGE_STATUS_REPLIED)

	// Dropped, the ask it carried fails.
	pending("three")
	f.must("session.retry", &apppb.RetrySession{SessionId: sidB, Drop: true})
	settled("three", apppb.MessageStatus_MESSAGE_STATUS_FAILED)
	f.reject("not_found", "session.retry", &apppb.RetrySession{SessionId: sidB})
}

// askStatus is where A's ask of text stands.
func askStatus(f *fixture, text string) apppb.MessageStatus {
	for _, m := range f.messages() {
		if m.GetKind() == apppb.MessageKind_MESSAGE_KIND_ASK && m.GetText() == text {
			return m.GetStatus()
		}
	}
	return apppb.MessageStatus_MESSAGE_STATUS_UNSPECIFIED
}

func TestCancelDropsANodeScheduledResume(t *testing.T) {
	f, c := newRetryFixture(t, time.Hour)
	c.failAll.Store(true)
	f.askB("pending recovery", 0)
	f.waitIdle(sidB)
	if f.session(sidB).GetRetry() == nil {
		t.Fatal("missing pending resume")
	}
	f.must("session.cancel", &apppb.CancelTurn{SessionId: sidB})
	if s := f.session(sidB); s.GetRetry() != nil || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_CANCELLED {
		t.Fatalf("pending resume not cancelled: %v", s)
	}
}
