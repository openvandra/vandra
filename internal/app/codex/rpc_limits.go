package codex

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

var _ app.PlanReader = (*Agent)(nil)

const (
	planReadMethod = "account/rateLimits/read"
	// planReadGap is the least time between two reads of the sign-in's limits.
	planReadGap = 30 * time.Second
	// planReadBackoff caps the wait after reads that failed one after another.
	planReadBackoff = time.Hour
)

// planRead is what the connection knows of reading the sign-in's limits.
// A read says the account as it stands, whatever turns asked for it, so
// one due stays due until a read succeeds or the connection closes.
type planRead struct {
	// due: an update came that no turn was given; reading: a read was
	// asked and app-server has not answered it, so it answers updates that
	// come meanwhile; asked is that read's request.
	due, reading, busy bool
	asked              int64
	next               time.Time
	failures           int
}

// backoff is the wait after failures reads failed in a row.
func backoff(failures int) time.Duration {
	wait := planReadGap
	for range failures {
		if wait >= planReadBackoff/2 {
			return planReadBackoff
		}
		wait *= 2
	}
	return wait
}

func (r *rpc) routeLimitsLocked(m message) {
	var target, provider string
	var mixed, home bool
	for thread, key := range r.providers {
		if target != "" && key != provider {
			mixed = true
		}
		if target == "" || thread < target {
			target, provider = thread, key
		}
		home = home || key == ""
	}
	switch {
	case target == "":
	case !mixed:
		r.deliverLocked(target, m)
	case home:
		if !r.plan.reading {
			r.plan.due = true
		}
	default:
		r.unattributed++
		if time.Since(r.unloggedAt) >= time.Minute {
			slog.Info("Codex rateLimits update given to no turn: turns of several providers, none of the sign-in's own", "count", r.unattributed)
			r.unattributed, r.unloggedAt = 0, time.Now()
		}
	}
}

func (r *rpc) hasHomeLocked() bool {
	for _, provider := range r.providers {
		if provider == "" {
			return true
		}
	}
	return false
}

// PlanLimits reads the sign-in's own limits when an update came while
// turns of several plans shared app-server and so could not be given to
// one: after a turn of the sign-in, or when asked while a turn of it runs;
// no sooner than planReadGap after the last read, or the backoff after
// reads that failed, which, after a turn, it says the Node is to wait.
// Never on a connection it would have to start.
func (a *Agent) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	a.mu.Lock()
	r := a.rpc
	closing := a.closing
	a.mu.Unlock()
	if closing || r == nil {
		return nil, nil
	}
	r.mu.Lock()
	p := &r.plan
	if !p.due || p.busy || r.err != nil || !afterTurn && !r.hasHomeLocked() {
		r.mu.Unlock()
		return nil, nil
	}
	if wait := time.Until(p.next); wait > 0 {
		r.mu.Unlock()
		if afterTurn {
			return nil, &app.PlanLater{After: wait}
		}
		return nil, nil
	}
	p.due, p.reading, p.busy = false, true, true
	r.mu.Unlock()
	windows, failure := r.readPlanLimits(ctx)
	r.mu.Lock()
	p.reading, p.busy, p.asked = false, false, 0
	closed := r.err != nil
	if failure == "" {
		p.failures = 0
		p.next = time.Now().Add(planReadGap)
	} else if !closed {
		p.failures++
		p.next = time.Now().Add(backoff(p.failures))
		p.due = true
	}
	count := p.failures
	r.mu.Unlock()
	switch {
	case failure == "":
		return windows, nil
	case closed:
		return nil, nil
	}
	slog.Warn("Codex rateLimits read failed", "reason", failure, "count", count)
	return nil, errors.New("codex plan read failed")
}

func (r *rpc) readPlanLimits(ctx context.Context) ([]*apppb.LimitWindow, string) {
	read, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var raw json.RawMessage
	err := r.call(read, planReadMethod, struct{}{}, &raw)
	if err == nil {
		err = read.Err()
	}
	if err != nil {
		var server *rpcError
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return nil, "timeout"
		case errors.Is(err, errClosed):
			return nil, "closed"
		case errors.As(err, &server):
			return nil, "rpc_" + strconv.Itoa(server.Code)
		default:
			return nil, "read"
		}
	}
	// The Node keeps a few windows only, the general limit's first; what
	// could not be read is logged by the parser and left out here.
	var kept []*apppb.LimitWindow
	seen := map[string]bool{}
	for _, window := range parseLimitsRead(raw) {
		if len(kept) == app.MaxLimitWindows || !app.ValidLimitWindow(window) || seen[window.GetId()] {
			continue
		}
		seen[window.GetId()] = true
		kept = append(kept, window)
	}
	if len(kept) == 0 {
		return nil, "decode"
	}
	return kept, ""
}
