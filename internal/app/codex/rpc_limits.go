package codex

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

// limitsRead is how the sign-in's own limits, read for a turn of it, reach
// that turn's subscriber: a method app-server never sends.
const limitsRead = "vandra/rateLimits/read"

var (
	// limitsReadInterval is the least time between two reads of the
	// sign-in's limits, and limitsReadBackoff the most after failures.
	limitsReadInterval = 30 * time.Second
	limitsReadBackoff  = time.Hour
	limitsReadTimeout  = 10 * time.Second
)

// routeLimitsLocked gives a rate limit update to a live turn of the plan
// it is about. Codex sends one with no thread: it is the plan's of whichever
// turn's response carried it. Turns of one plan alone make it theirs. With
// turns of several, it may be any one's, and is given to none; the
// sign-in's own limits are read instead, by limit id, which say whose they
// are, for a turn of it. Called with r.mu held.
func (r *rpc) routeLimitsLocked(m message) {
	var target, home, provider string
	mixed := false
	for thread, key := range r.providers {
		if target != "" && key != provider {
			mixed = true
		}
		if target == "" || thread < target {
			target, provider = thread, key
		}
		if key == "" && (home == "" || thread < home) {
			home = thread
		}
	}
	switch {
	case target == "":
	case !mixed:
		r.deliverLocked(target, m)
	case home != "":
		select {
		case r.limitsDue <- struct{}{}:
		default:
		}
	default:
		r.unattributed++
		if time.Since(r.unloggedAt) >= time.Minute {
			slog.Info("Codex rateLimits update given to no turn: turns of several providers, none of the sign-in's own", "count", r.unattributed)
			r.unattributed, r.unloggedAt = 0, time.Now()
		}
	}
}

// readLimits reads the sign-in's own limits when asked, at most once each
// limitsReadInterval, waiting longer after each failure, until the
// connection ends.
func (r *rpc) readLimits() {
	wait := limitsReadInterval
	for {
		select {
		case <-r.done:
			return
		case <-r.limitsDue:
		}
		ctx, cancel := context.WithTimeout(context.Background(), limitsReadTimeout)
		var raw json.RawMessage
		err := r.call(ctx, "account/rateLimits/read", map[string]any{}, &raw)
		cancel()
		if err != nil {
			slog.Warn("Codex rateLimits read failed", "err", err, "retry", wait)
		} else {
			wait = limitsReadInterval
			r.deliverHome(message{Method: limitsRead, Params: raw})
		}
		select {
		case <-r.done:
			return
		case <-time.After(wait):
		}
		if err != nil {
			wait = min(wait*2, limitsReadBackoff)
		}
	}
}

// deliverHome gives m to a live turn of the sign-in's own, if one is left.
func (r *rpc) deliverHome(m message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	home := ""
	for thread, key := range r.providers {
		if key == "" && (home == "" || thread < home) {
			home = thread
		}
	}
	if home != "" {
		r.deliverLocked(home, m)
	}
}
