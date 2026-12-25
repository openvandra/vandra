package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// promptRetry is how soon a sweep that failed, or failed one thing, is
// tried again.
const promptRetry = time.Minute

// promptClock wakes the prompt loop; now, when set, stands in for the
// clock in tests.
type promptClock struct {
	poke chan struct{}
	now  func() time.Time
}

// promptLoop expires prompts, drops closed ones' rows after
// closedPromptAge and keys after promptKeyAge, from what is stored, so an
// expiry holds across restarts.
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
			next = promptRetry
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

// sweepPrompts does what is due at now, each prompt and key in a write of
// its own, so that one that cannot be done is logged and left, and the
// rest are still done. It says how long until more is due.
func (a *App) sweepPrompts(ctx context.Context) (time.Duration, error) {
	now := a.promptNow()
	ms := now.UnixMilli()
	next := now.Add(promptKeyAge)
	soon := func(t time.Time) {
		if t.Before(next) {
			next = t
		}
	}
	var expire, drop []string
	err := a.eachEntity(ctx, promptRows, func(b []byte) {
		p := &apppb.Prompt{}
		if proto.Unmarshal(b, p) != nil {
			return
		}
		switch c := p.GetClosed(); {
		case c == nil && p.GetExpiresMs() <= ms:
			expire = append(expire, p.GetId())
			soon(now.Add(closedPromptAge))
		case c == nil:
			soon(time.UnixMilli(p.GetExpiresMs()))
		case c.GetAtMs()+closedPromptAge.Milliseconds() <= ms:
			drop = append(drop, p.GetId())
		default:
			soon(time.UnixMilli(c.GetAtMs()).Add(closedPromptAge))
		}
	})
	if err != nil {
		return 0, err
	}
	var aged []promptKey
	err = a.eachEntity(ctx, promptKeyRows, func(b []byte) {
		var k promptKey
		switch {
		case json.Unmarshal(b, &k) != nil:
		case !k.young(now):
			aged = append(aged, k)
		default:
			soon(time.UnixMilli(k.Created).Add(promptKeyAge))
		}
	})
	if err != nil {
		return 0, err
	}
	failed := false
	for _, id := range expire {
		failed = !a.sweepOne(ctx, "expiring a prompt", id, func(tx state.Tx) error {
			_, err := a.closePrompt(tx, nil, id, &apppb.PromptClosing{Outcome: apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED, AtMs: ms})
			return err
		}) || failed
	}
	for _, id := range drop {
		failed = !a.sweepOne(ctx, "dropping a closed prompt", id, func(tx state.Tx) error {
			return tx.Delete(promptRows, id)
		}) || failed
	}
	for _, k := range aged {
		failed = !a.sweepOne(ctx, "dropping a prompt key", k.Prompt, func(tx state.Tx) error {
			return dropPromptKey(tx, k, now)
		}) || failed
	}
	if failed {
		soon(now.Add(promptRetry))
	}
	return max(next.Sub(now), 0), ctx.Err()
}

// sweepOne does one thing the sweep found due, logging it if it fails;
// it says whether it was done.
func (a *App) sweepOne(ctx context.Context, what, prompt string, f func(state.Tx) error) bool {
	err := a.srv.Update(ctx, f)
	if err != nil && ctx.Err() == nil {
		slog.Warn(what, "prompt", prompt, "error", err)
	}
	return err == nil
}

// dropPromptKey removes key k, past its day at now, and what its session
// and the Node count of keys of the day.
func dropPromptKey(tx state.Tx, k promptKey, now time.Time) error {
	// The key may have been asked under again since it was read.
	var kept promptKey
	if ok, err := loadLedgerRow(tx, promptKeyRows, k.Op, &kept); err != nil || ok && kept.young(now) {
		return err
	}
	if err := tx.Delete(promptKeyRows, k.Op); err != nil {
		return err
	}
	var sp sessionPrompts
	if ok, err := loadLedgerRow(tx, promptSessionRows, k.Session, &sp); err != nil {
		return err
	} else if ok {
		sp.prune(now)
		if len(sp.Keys) == 0 {
			if err := tx.Delete(promptSessionRows, k.Session); err != nil {
				return err
			}
		} else if err := saveLedgerRow(tx, promptSessionRows, k.Session, &sp); err != nil {
			return err
		}
	}
	var np nodePrompts
	if _, err := loadLedgerRow(tx, promptLedger, promptIndex, &np); err != nil {
		return err
	}
	np.prune(now)
	return saveLedgerRow(tx, promptLedger, promptIndex, &np)
}
