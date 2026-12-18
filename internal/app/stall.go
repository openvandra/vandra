package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Bowl42/keywire/go/state"
)

// stallAfter is how long a turn may go without a sign of life from its agent
// before it is stopped. Agents bound their own tools well below this, so
// silence this long means a call that will never return, such as a wedged
// tool server.
const stallAfter = 30 * time.Minute

// quietShare is the share of the stall a turn may be silent for before
// the session says so, and recheck how often a quiet turn is looked at
// again, to see it come back.
const (
	quietShare = 3
	recheck    = 5 * time.Second
)

// errStalled is the cause a stalled turn is cancelled with.
var errStalled = errors.New("app: the agent stopped responding")

func stalledMessage(d time.Duration) string {
	return fmt.Sprintf("The agent showed no sign of life for %v, so Vandra stopped the turn.", d)
}

// watch stops t once it has been silent for t.stall, not counting time
// spent waiting for the user to answer a request or for earlier work; from a third of that on,
// the session says it is quiet. It returns when t ends.
func (a *App) watch(t *turn) {
	d := t.stall
	quietAfter := d / quietShare
	timer := time.NewTimer(quietAfter)
	defer timer.Stop()
	// quiet is since when the session says the agent has been silent.
	var quiet time.Time
	setQuiet := func(since time.Time) {
		quiet = since
		a.markQuiet(t, since)
	}
	for {
		select {
		case <-t.ctx.Done():
			return
		case now := <-timer.C:
			a.mu.Lock()
			waiting := t.asks > 0 || t.calls > 0 || t.earlierWaiting
			a.mu.Unlock()
			if waiting {
				// Ask stamps the turn when the request ends.
				if !quiet.IsZero() {
					setQuiet(time.Time{})
				}
				timer.Reset(quietAfter)
				continue
			}
			last := time.Unix(0, t.alive.Load())
			silent := now.Sub(last)
			switch {
			case silent >= d:
				t.cancel(errStalled)
				return
			case silent >= quietAfter:
				// Silent again after a sign of life, it is so since then.
				if !quiet.Equal(last) {
					setQuiet(last)
				}
				timer.Reset(min(recheck, quietAfter, d-silent))
			default:
				if !quiet.IsZero() {
					setQuiet(time.Time{})
				}
				timer.Reset(quietAfter - silent)
			}
		}
	}
}

// markQuiet records on t's session that its agent has been silent since
// since, or with the zero time that it is no longer.
func (a *App) markQuiet(t *turn, since time.Time) {
	ctx, cancel := context.WithTimeout(t.ctx, endTimeout)
	defer cancel()
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		a.mu.Lock()
		current := a.active[t.ref.ID] == t
		a.mu.Unlock()
		if !current {
			return nil // its end has cleared the session
		}
		s, err := loadSession(tx, t.ref.ID)
		if err != nil {
			return err
		}
		s.QuietSinceMs, s.StopAtMs = 0, 0
		if !since.IsZero() {
			s.QuietSinceMs, s.StopAtMs = since.UnixMilli(), since.Add(t.stall).UnixMilli()
		}
		return saveSession(tx, s)
	})
}

func (o *output) Alive() { o.t.alive.Store(time.Now().UnixNano()) }
