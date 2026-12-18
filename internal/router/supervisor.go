package router

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Plugin serializes calls without queues and restarts failed processes on demand.
type Plugin struct {
	mu     sync.Mutex
	ctx    context.Context
	id     string
	argv   []string
	child  *process
	retry  time.Time
	delay  time.Duration
	info   atomic.Pointer[RouterInfo]
	closed bool
}

func Start(ctx context.Context, id string, argv []string) (*Plugin, error) {
	p := &Plugin{ctx: ctx, id: id, argv: append([]string(nil), argv...), delay: 3 * time.Second}
	child, err := startProcess(ctx, id, argv, os.Environ())
	if err != nil {
		p.failed()
		return p, err
	}
	p.child = child
	p.info.Store(&child.identity)
	return p, nil
}
func (p *Plugin) Info() RouterInfo {
	if info := p.info.Load(); info != nil {
		return RouterInfo{ID: info.ID, Name: info.Name, Capabilities: append([]string(nil), info.Capabilities...)}
	}
	return RouterInfo{ID: p.id, Name: p.id}
}
func (p *Plugin) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	if p.child != nil {
		p.child.Close()
	}
}
func (p *Plugin) failed() {
	if p.child != nil {
		p.child.Close()
		p.child = nil
	}
	p.retry = time.Now().Add(p.delay)
	p.delay = min(p.delay*2, 30*time.Second)
}

// Route falls back to the user's pick for every unavailable or invalid decision.
func (p *Plugin) Route(ctx context.Context, request RouteRequest) RouteDecision {
	d, _ := p.Decide(ctx, request)
	return d
}

// Decide is Route, saying why it fell back.
func (p *Plugin) Decide(ctx context.Context, request RouteRequest) (RouteDecision, error) {
	fallback := RouteDecision{Candidate: request.Pick}
	if ValidateRequest(request) != nil {
		return fallback, ErrRequest
	}
	if !p.mu.TryLock() {
		return fallback, ErrBusy
	}
	defer p.mu.Unlock()
	if p.closed || p.ctx.Err() != nil {
		return fallback, ErrClosed
	}
	if p.child != nil && p.child.stopped.Load() {
		p.failed()
	}
	if p.child == nil {
		if time.Now().Before(p.retry) {
			return fallback, ErrBackoff
		}
		child, err := startProcess(p.ctx, p.id, p.argv, os.Environ())
		if err != nil {
			p.failed()
			return fallback, errors.Join(ErrStart, err)
		}
		// A restarted process cannot gain permission to read content.
		if info := p.info.Load(); info != nil && !sameInfo(child.identity, *info) {
			child.Close()
			p.failed()
			return fallback, ErrChanged
		}
		if p.info.Load() == nil {
			p.info.Store(&child.identity)
			// This request predates the capability disclosure.
			request.Content = nil
		}
		p.child = child
	}
	decision, err := p.child.Route(ctx, request)
	if err != nil {
		p.failed()
		return fallback, err
	}
	p.delay = 3 * time.Second
	return decision, nil
}
func sameInfo(a, b RouterInfo) bool {
	return a.ID == b.ID && a.Name == b.Name && len(a.Capabilities) == len(b.Capabilities) && (len(a.Capabilities) == 0 || a.Capabilities[0] == b.Capabilities[0])
}
func ValidateRequest(r RouteRequest) error {
	if len(r.Candidates) == 0 || len(r.Candidates) > MaxCandidates {
		return errors.New("router: invalid candidate count")
	}
	seen := make(map[string]bool, len(r.Candidates))
	for _, c := range r.Candidates {
		if !candidateID(c.ID) || seen[c.ID] {
			return errors.New("router: invalid candidate id")
		}
		seen[c.ID] = true
	}
	if !candidateID(r.Pick) || (r.Previous != "" && !candidateID(r.Previous)) {
		return errors.New("router: invalid conversation")
	}
	return nil
}
func candidateID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for _, c := range id {
		if (c < 'a' || c > 'f') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
func ValidateDecision(r RouteRequest, d RouteDecision) error {
	if len(d.Fallbacks) > MaxFallbacks {
		return errors.New("router: too many fallbacks")
	}
	allowed := make(map[string]bool, len(r.Candidates))
	for _, c := range r.Candidates {
		allowed[c.ID] = true
	}
	seen := map[string]bool{}
	for _, id := range append([]string{d.Candidate}, d.Fallbacks...) {
		if !candidateID(id) || !allowed[id] || seen[id] {
			return errors.New("router: invalid decision")
		}
		seen[id] = true
	}
	return nil
}
