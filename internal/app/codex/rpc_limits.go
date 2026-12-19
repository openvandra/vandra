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

type planReadState uint8

const (
	planIdle planReadState = iota
	planDue
	planReading
	planAbandoned
)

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
		if r.planRead == planIdle {
			r.planRead = planDue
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
		switch r.planRead {
		case planDue:
			r.planRead = planIdle
		case planReading:
			r.planRead = planAbandoned
		}
	}
}

// PlanLimits reads the sign-in's own limits after a turn of it, when an
// update came while turns of several plans shared app-server and so could
// not be given to one; never on a connection it would have to start.
func (a *Agent) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	a.mu.Lock()
	r := a.rpc
	closing := a.closing
	a.mu.Unlock()
	if closing || r == nil {
		return nil, nil
	}
	r.mu.Lock()
	if r.planRead != planDue || r.err != nil || !afterTurn && !r.hasHomeLocked() {
		r.mu.Unlock()
		return nil, nil
	}
	r.planRead = planReading
	r.mu.Unlock()

	windows, failure := r.readPlanLimits(ctx)
	r.mu.Lock()
	retry := r.planRead == planReading && failure != ""
	r.planRead = planIdle
	if retry {
		r.planRead = planDue
	}
	if failure != "" {
		r.readFailures++
	}
	count := r.readFailures
	r.mu.Unlock()
	if failure != "" {
		slog.Warn("Codex rateLimits read failed", "reason", failure, "count", count)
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
