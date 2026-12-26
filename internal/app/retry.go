package app

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// defaultRetryDelays are how long the Node waits before each resume of a
// turn that failed for a passing reason; there are as many resumes.
var defaultRetryDelays = []time.Duration{30 * time.Second}

// passingSigns are what a failure that is likely to pass says: a service
// busy, unavailable, rate limited or out of reach for a while.
var passingSigns = []string{
	"429", "500 internal server error", "502", "503", "504", "529",
	"overloaded", "rate limit", "rate_limit", "too many requests",
	"service unavailable", "no capacity", "temporarily", "try again",
	"timed out", "timeout", "connection reset", "connection refused",
	"stream disconnected", "stream error",
}

// passing says whether a turn that failed with why may succeed if resumed
// a little later.
func passing(why string) bool {
	why = strings.ToLower(why)
	for _, sign := range passingSigns {
		if strings.Contains(why, sign) {
			return true
		}
	}
	return false
}

// retryLater sets s to resume, later, its turn that was attempt (0 for
// one the Node did not resume) and failed with why, carrying messages,
// if the failure looks passing and resumes are left. It reports whether
// it did.
func (a *App) retryLater(s *apppb.Session, attempt uint32, why string, messages []string) bool {
	if int(attempt) >= len(a.retryDelays) || !passing(why) || s.GetElsewhere() != nil || s.GetUnlisted() {
		return false
	}
	at := time.Now().Add(a.retryDelays[attempt])
	s.Retry = &apppb.Retry{AtMs: at.UnixMilli(), Attempt: attempt + 1, Of: uint32(len(a.retryDelays)), Why: truncate(why, maxNoticeWhy), Messages: messages}
	a.scheduleRetry(s.GetId(), at)
	return true
}

// retryText is the message that resumes a turn as r says.
func retryText(r *apppb.Retry) string {
	if r.GetText() != "" {
		return r.GetText()
	}
	return fmt.Sprintf(`<vandra-retry attempt="%d" of="%d">Your last turn stopped before it finished: %s
Go on from where you left off; what you did before it stopped is kept.</vandra-retry>`,
		r.GetAttempt(), r.GetOf(), html.EscapeString(r.GetWhy()))
}

// takeRetry hands the asks s's pending resume carries to m, a message the
// user or another session sends it, which goes on in its place. It
// reports whether s changed.
func (a *App) takeRetry(s *apppb.Session, m *apppb.QueuedMessage) bool {
	r := s.GetRetry()
	if r == nil || m.GetCommand() != nil || m.GetRetry() != 0 || m.GetLimit() || m.GetWatch() != nil {
		return false
	}
	m.Messages = append(r.GetMessages(), m.GetMessages()...)
	s.Retry = nil
	a.unscheduleRetry(s.GetId())
	return true
}

// scheduleRetry has session id looked at by resumeFailed at at, or
// sooner if it already is: each look schedules the next it needs.
func (a *App) scheduleRetry(id string, at time.Time) {
	a.mu.Lock()
	if was, ok := a.retries[id]; !ok || at.Before(was) {
		a.retries[id] = at
	}
	a.mu.Unlock()
	select {
	case a.retryPoke <- struct{}{}:
	default:
	}
}

func (a *App) unscheduleRetry(id string) {
	a.mu.Lock()
	delete(a.retries, id)
	a.mu.Unlock()
}

// retryLoop resumes each session whose resume is due.
func (a *App) retryLoop(ctx context.Context) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		now := time.Now()
		next := now.Add(time.Hour)
		var due []string
		a.mu.Lock()
		for id, at := range a.retries {
			if !at.After(now) {
				due = append(due, id)
				delete(a.retries, id)
			} else if at.Before(next) {
				next = at
			}
		}
		a.mu.Unlock()
		for _, id := range due {
			if err := a.resumeFailed(ctx, id); err != nil && ctx.Err() == nil {
				slog.Warn("resuming a failed turn", "session", id, "error", err)
			}
		}
		if len(due) > 0 {
			continue
		}
		timer.Reset(time.Until(next))
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-a.retryPoke:
		}
	}
}

// resumeFailed sends session id the message that resumes its failed turn, once
// due, if it still waits to be, and starts its queue where it waited for
// earlier work or a slot and no longer must.
func (a *App) resumeFailed(ctx context.Context, id string) error {
	return a.updateAsking(ctx, id, func(tx state.Tx, ask **heldAsk) error {
		s, err := loadSession(tx, id)
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := a.resumeEarlier(tx, s, ask); err != nil {
			return err
		}
		r := s.GetRetry()
		if r == nil {
			return a.resumeReplies(tx, s)
		}
		if at := time.UnixMilli(r.GetAtMs()); time.Now().Before(at) {
			a.scheduleRetry(id, at)
			return nil
		}
		// Archived or taken elsewhere since: no one waits on it here.
		if s.GetUnlisted() || s.GetElsewhere() != nil {
			return a.dropRetry(tx, s)
		}
		// A turn of the agent's own runs: after it.
		if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			a.scheduleRetry(id, time.Now().Add(a.retryDelays[0]))
			return nil
		}
		s.Retry = nil
		if _, err := a.submit(tx, s, &apppb.QueuedMessage{Text: retryText(r), Messages: r.GetMessages(), Retry: r.GetAttempt(), Limit: r.GetLimit()}, true); err != nil {
			if admissionFull(err) {
				a.scheduleRetry(id, time.Now().Add(time.Second))
				return nil
			}
			return err
		}
		return saveSession(tx, s)
	})
}

// dropRetry gives up s's pending resume: the asks it carried are answered
// as failed.
func (a *App) dropRetry(tx state.Tx, s *apppb.Session) error {
	r := s.GetRetry()
	s.Retry = nil
	a.unscheduleRetry(s.GetId())
	if err := a.settleCarried(tx, s.GetId(), r.GetMessages(), apppb.TurnStatus_TURN_STATUS_FAILED, "", r.GetWhy()); err != nil {
		return err
	}
	return saveSession(tx, s)
}

// retrySession is "session.retry".
func (a *App) retrySession(tx state.Tx, m *apppb.RetrySession) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if s.GetRetry() == nil {
		return &state.Rejection{Code: "not_found", Message: "the session waits for no retry"}
	}
	if m.GetDrop() {
		return a.dropRetry(tx, s)
	}
	at := time.Now()
	s.Retry.AtMs = at.UnixMilli()
	a.scheduleRetry(s.GetId(), at)
	return saveSession(tx, s)
}
