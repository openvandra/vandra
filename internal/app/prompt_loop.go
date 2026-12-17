package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// promptClock wakes the prompt loop; now, when set, stands in for the
// clock in tests.
type promptClock struct {
	poke chan struct{}
	now  func() time.Time
}

// promptLoop expires prompts, drops closed ones' rows after
// closedPromptAge and their keys after promptKeyAge, from what is stored,
// so an expiry holds across restarts.
func (a *App) promptLoop(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-a.prompts.poke:
		}
		next, err := a.sweepPrompts(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("sweeping prompts", "error", err)
			next = time.Second
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(next)
	}
}

// sweepPrompts does what is due at now, and says how long until more is.
func (a *App) sweepPrompts(ctx context.Context) (time.Duration, error) {
	now := a.promptNow()
	next := now.Add(promptKeyAge)
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		keys, err := loadPromptKeys(tx)
		if err != nil || len(keys) == 0 {
			return err
		}
		ms := now.UnixMilli()
		var expired []string
		for _, k := range keys {
			if k.pending() && k.Expires <= ms {
				expired = append(expired, k.Prompt)
			}
		}
		for _, id := range expired {
			if _, err := a.closePrompt(tx, nil, id, &apppb.PromptClosing{Outcome: apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED, AtMs: ms}); err != nil {
				return err
			}
		}
		if keys, err = loadPromptKeys(tx); err != nil {
			return err
		}
		kept := keys[:0]
		changed := false
		for _, k := range keys {
			due := time.UnixMilli(k.Expires)
			switch {
			case k.pending():
			case !k.Dropped && k.Closed+closedPromptAge.Milliseconds() <= ms:
				if err := tx.Delete(promptRows, k.Prompt); err != nil {
					return err
				}
				k.Dropped, changed = true, true
			case !k.Dropped:
				due = time.UnixMilli(k.Closed).Add(closedPromptAge)
			}
			if k.Dropped {
				due = time.UnixMilli(k.Created).Add(promptKeyAge)
				if !due.After(now) {
					changed = true
					continue
				}
			}
			if due.Before(next) {
				next = due
			}
			kept = append(kept, k)
		}
		if !changed {
			return nil
		}
		return kept.save(tx)
	})
	return max(next.Sub(now), 0), err
}
