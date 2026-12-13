package app

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// limitReached is the code of a turn that stopped at a plan limit.
const limitReached = "limit_reached"

// maxResumeText bounds what a resume at a limit's reset says.
const maxResumeText = 1000

// defaultLimitSlack is how long after a limit resets its resume waits,
// for a clock here a little ahead of the provider's.
const defaultLimitSlack = time.Minute

// noteLimits keeps, from windows the turn observed, when the latest of
// those it reached resets.
func (t *turn) noteLimits(windows []*apppb.LimitWindow) {
	now := time.Now().UnixMilli()
	for _, w := range windows {
		reset := w.GetResetsAtMs()
		if w.GetStatus() != apppb.LimitStatus_LIMIT_STATUS_REACHED || reset <= now {
			continue
		}
		for {
			old := t.limitReset.Load()
			if reset <= old || t.limitReset.CompareAndSwap(old, reset) {
				break
			}
		}
	}
}

// markLimited says, on o, that its failed turn t stopped at a plan limit
// and when it resets, if it did. A turn that saw a limit reached and then
// failed for another reason without a code is taken to have stopped at
// it: going on after the reset is what the user can do either way.
func markLimited(o *apppb.TurnOutcome, t *turn) {
	if reset := t.limitReset.Load(); reset > time.Now().UnixMilli() && o.GetCode() == "" {
		o.Code, o.LimitResetMs = limitReached, reset
	}
}

// resumeAtReset is "session.resumeAtReset".
func (a *App) resumeAtReset(tx state.Tx, m *apppb.ResumeAtReset) error {
	text := strings.TrimSpace(m.GetText())
	if text == "" || len(text) > maxResumeText || !utf8.ValidString(text) {
		return invalid("the text to go on with is empty, too long or not UTF-8")
	}
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	o := s.GetLastTurn()
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetRetry() != nil || s.GetElsewhere() != nil || s.GetUnlisted() ||
		o.GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || o.GetCode() != limitReached {
		return &state.Rejection{Code: "not_limited", Message: "the session's last turn did not stop at a plan limit"}
	}
	if err := a.mayRun(tx, s, apppb.AgentUse_AGENT_USE_SCHEDULED); err != nil {
		return err
	}
	if err := a.activeSlot(tx, s.Id, false); err != nil {
		return err
	}
	at := time.UnixMilli(o.GetLimitResetMs()).Add(a.limitSlack)
	if now := time.Now(); at.Before(now) {
		at = now
	}
	s.Retry = &apppb.Retry{AtMs: at.UnixMilli(), Why: truncate(o.GetError(), maxNoticeWhy), Limit: true, Text: text}
	a.scheduleRetry(s.GetId(), at)
	return saveSession(tx, s)
}
