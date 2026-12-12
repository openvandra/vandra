package app

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/exit"
)

func exitRoute(via string) string {
	if via == "" {
		return "direct"
	}
	u, err := url.Parse(via)
	if err != nil {
		return "relay"
	}
	return u.Host
}

// A relay or lender explicitly at capacity answered us. Neither that
// response nor cancellation of a losing race indicates packet loss.
func (q *exitQuality) missed(ctx context.Context, via string, err error) {
	var failure *state.Failure
	var rejection *state.Rejection
	if ctx.Err() == context.Canceled || errors.Is(err, keywire.ErrBusy) || errors.Is(err, keywire.ErrRefused) || errors.As(err, &failure) || errors.As(err, &rejection) {
		return
	}
	q.record(via, time.Now(), 0)
}

func (q *exitQuality) probe(ctx context.Context, via string, cl *state.Client) ([]byte, error) {
	probe, cancel := context.WithTimeout(ctx, exitProbeLimit)
	defer cancel()
	start := time.Now()
	b, err := cl.Query(probe, "exit.addresses", nil)
	if ctx.Err() == context.Canceled {
		return nil, ctx.Err()
	}
	if err != nil {
		q.missed(ctx, via, err)
	} else {
		q.record(via, time.Now(), time.Since(start))
	}
	return b, err
}

// Probe one alternate at a time so even a long list costs at most one
// temporary guest slot. Confirm a likely winner on the very next tick.
func (a *App) monitorExit(ctx context.Context, entry *exitPoolEntry, relays []string, q *exitQuality) {
	// Spread out callers sharing the same lending Node.
	tick := time.NewTimer(exitHeartbeat/2 + rand.N(exitHeartbeat))
	defer tick.Stop()

	next := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			tick.Reset(exitHeartbeat + rand.N(2*time.Second))
		}
		q.mu.Lock()
		candidate := q.challenger
		q.mu.Unlock()
		if candidate == "" || candidate == entry.via {
			for {
				candidate = relays[next]
				next = (next + 1) % len(relays)
				if candidate != entry.via {
					break
				}
			}
		}
		if !a.checkExitRoute(ctx, entry, q, candidate) {
			return
		}
	}
}

// A released stream can still have a half-close or stop in flight.
func (entry *exitPoolEntry) readyToSwitch(now time.Time) bool {
	return entry.refs == 0 && now.Sub(entry.idleSince) >= exit.GivenWait+time.Second && now.Before(entry.idleUntil)
}

// Never let multiple Exits on this Node compete for background guest slots.
func (p *exitPool) beginProbe(entry *exitPoolEntry) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.probing || len(p.dials) > 0 || p.conns[entry.id] != entry || !entry.readyToSwitch(time.Now()) {
		return false
	}
	p.probing = true
	return true
}

func (p *exitPool) endProbe() {
	p.mu.Lock()
	p.probing = false
	p.mu.Unlock()
}

func (a *App) checkExitRoute(ctx context.Context, entry *exitPoolEntry, q *exitQuality, candidate string) bool {
	p := &a.exitPool
	p.mu.Lock()
	current := p.conns[entry.id] == entry && !entry.closed && !a.exitOff.Load()
	p.mu.Unlock()
	if !current || (!entry.expires.IsZero() && !time.Now().Before(entry.expires)) {
		return false
	}
	_, _ = q.probe(ctx, entry.via, entry.client)
	if !p.beginProbe(entry) {
		return true
	}
	defer p.endProbe()
	if !q.worthComparing(entry.via, time.Now()) {
		return true
	}
	// Never reuse a dial exception after a grant, key or policy change.
	e, addresses, err := a.exitDestination(ctx, entry.id)
	if err != nil {
		return true
	}
	if e.Removed || e.Host == nil {
		return false
	}
	kp, err := a.exitKey(entry.id)
	if err != nil {
		return false
	}
	allowed, err := parseExitDialAddresses(addresses)
	if err != nil {
		return false
	}
	fp, _ := exitDialFingerprints(e, kp, allowed)
	if fp != entry.fp {
		return false
	}
	public, err := exitDialContext(ctx, addresses)
	if err != nil {
		return false
	}
	dial, cancel := context.WithTimeout(public, 10*time.Second)
	c, err := keywire.DialAnonymousRelay(dial, "vandra", candidate, keywire.NetworkID(e.Host.Network), keywire.Key(e.Host.HostKey), kp, e.Share, nil, Domain)
	cancel()
	if err != nil {
		q.missed(ctx, candidate, err)
		q.resetChallenge()
		return true
	}
	go refuseExitQueries(c)
	cl, err := state.NewClient(c, state.ClientOptions{})
	if err == nil {
		_, err = q.probe(ctx, candidate, cl)
	}
	if err != nil {
		_ = c.Close()
		q.resetChallenge()
		return true
	}
	if !q.better(e.Host.Relays, entry.via, candidate, time.Now()) {
		_ = c.Close()
		return true
	}
	replacement := &exitPoolEntry{
		quality: q,
		id:      entry.id, fp: entry.fp, policyFP: entry.policyFP,
		public: kp.Public, via: candidate, conn: c, client: cl, expires: entry.expires,
	}
	refresh, stop := context.WithCancel(context.Background())
	replacement.stopRefresh = stop
	if !a.swapIdleExit(entry, replacement, q) {
		replacement.closeNow()
		return true
	}
	entry.closeNow()
	slog.Info("exit relay changed", "exit", entry.id, "from", exitRoute(entry.via), "to", exitRoute(candidate))
	a.watchExit(refresh, replacement, e)
	return false
}

func (a *App) swapIdleExit(old, next *exitPoolEntry, q *exitQuality) bool {
	p := &a.exitPool
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.conns[old.id] != old || old.closed || !old.readyToSwitch(now) || a.exitOff.Load() {
		return false
	}
	if (!old.expires.IsZero() && !now.Before(old.expires)) || connDone(next.conn) {
		return false
	}
	q.mu.Lock()
	q.switched = now
	q.challenger = ""
	q.mu.Unlock()
	old.retired = true
	p.markClosedLocked(old)
	next.idleSince = old.idleSince
	next.idleUntil = old.idleUntil
	p.armIdleLocked(next)
	p.live[next] = struct{}{}
	p.conns[next.id] = next
	a.noteExitVia(next.id, next.via)
	return true
}
