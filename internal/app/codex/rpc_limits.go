package codex

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
)

var _ app.PlanReader = (*Agent)(nil)

const (
	// planReadGap is the least time between two reads of the sign-in's limits.
	planReadGap = 30 * time.Second
	// planReadBackoff caps the wait after reads that failed one after another.
	planReadBackoff = time.Hour
)

// planRead is what the connection knows of reading the sign-in's limits.
// gen changes when the turns a read is for have all gone, so an answer to
// a read begun before is dropped, and a read due since is kept.
type planRead struct {
	due, reading bool
	gen, readGen uint64
	next         time.Time
	failures     int
}

// drop forgets a read due, and makes the one under way stale.
func (p *planRead) drop() {
	p.due = false
	p.gen++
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
		// A read under way for these turns answers this update too.
		if !r.plan.reading || r.plan.readGen != r.plan.gen {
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

func (r *rpc) abandonProviderLocked(thread string) {
	provider, live := r.providers[thread]
	delete(r.providers, thread)
	if live && provider == "" && !r.hasHomeLocked() {
		r.plan.drop()
	}
}

// PlanLimits reads the sign-in's own limits after a turn of it, when an
// update came while turns of several plans shared app-server and so could
// not be given to one; never on a connection it would have to start, nor
// sooner than planReadGap after the last read, or the backoff after reads
// that failed.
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
	if !p.due || p.reading || r.err != nil || time.Now().Before(p.next) || !afterTurn && !r.hasHomeLocked() {
		r.mu.Unlock()
		return nil, nil
	}
	p.due, p.reading, p.readGen = false, true, p.gen
	r.mu.Unlock()

	windows, failure := r.readPlanLimits(ctx)
	r.mu.Lock()
	p.reading = false
	current := p.readGen == p.gen
	if failure == "" {
		p.failures = 0
		p.next = time.Now().Add(planReadGap)
	} else {
		p.failures++
		p.next = time.Now().Add(backoff(p.failures))
		p.due = p.due || current
	}
	count := p.failures
	r.mu.Unlock()
	if failure != "" {
		slog.Warn("Codex rateLimits read failed", "reason", failure, "count", count)
	}
	switch {
	case !current:
		slog.Info("Codex rateLimits read dropped", "reason", "stale")
		return nil, nil
	case failure != "":
		return nil, errors.New("codex plan read failed")
	}
	return windows, nil
}

func (r *rpc) readPlanLimits(ctx context.Context) ([]*apppb.LimitWindow, string) {
	read, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var raw json.RawMessage
	err := r.call(read, "account/rateLimits/read", struct{}{}, &raw)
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
