package app

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"slices"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/exit"
)

func exitRoute(via string) string {
	if via == "" {
		return "direct"
	}
	return "relay"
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
	next := 0
	runExitMonitor(ctx, slices.Index(relays, entry.via), func() (int, exitRouteResult) {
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
		return slices.Index(relays, candidate), a.checkExitRoute(ctx, entry, q, candidate)
	})
}

func runExitMonitor(ctx context.Context, route int, check func() (int, exitRouteResult)) {
	// Spread out callers sharing the same lending Node.
	tick := time.NewTimer(exitHeartbeat/2 + rand.N(exitHeartbeat))
	defer tick.Stop()

	// Relay positions distinguish routes without exposing addresses or Exit IDs.
	log := slog.With("route", route)
	retries, target := 0, -1
	reason := "canceled"
	defer func() {
		log.Info("exit monitor stopped", "reason", reason, "retries", retries, "candidate", target)
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		var result exitRouteResult
		target, result = check()
		if result.stop != "" {
			reason = result.stop
			return
		}
		if ctx.Err() != nil {
			return
		}
		if result.retry != "" {
			retries++
			delay := exitRetryDelay(retries)
			log.Warn("exit monitor retry", "reason", result.retry, "retries", retries, "candidate", target, "delay", delay)
			tick.Reset(delay)
			continue
		}
		retries = 0
		tick.Reset(exitHeartbeat + rand.N(2*time.Second))
	}
}

func exitRetryDelay(attempt int) time.Duration {
	return min(exitHeartbeat, time.Second<<min(attempt-1, 4))
}

// The zero value resumes the normal heartbeat.
type exitRouteResult struct {
	stop  string
	retry string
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

func (a *App) checkExitRoute(ctx context.Context, entry *exitPoolEntry, q *exitQuality, candidate string) exitRouteResult {
	p := &a.exitPool
	p.mu.Lock()
	current := p.conns[entry.id] == entry && !entry.closed
	p.mu.Unlock()
	switch {
	case ctx.Err() != nil:
		return exitRouteResult{stop: "canceled"}
	case a.exitOff.Load():
		return exitRouteResult{stop: "disabled"}
	case !current:
		return exitRouteResult{stop: "retired"}
	case !entry.expires.IsZero() && !time.Now().Before(entry.expires):
		return exitRouteResult{stop: "expired"}
	}
	// A missed heartbeat can itself make an alternate worth trying.
	var heartbeat exitRouteResult
	if _, err := q.probe(ctx, entry.via, entry.client); err != nil {
		heartbeat.retry = "heartbeat"
	}
	if !p.beginProbe(entry) {
		return heartbeat
	}
	defer p.endProbe()
	if !q.worthComparing(entry.via, time.Now()) {
		return heartbeat
	}
	// Never reuse a dial exception after a grant, key or policy change.
	e, addresses, err := a.exitDestination(ctx, entry.id)
	if err != nil {
		var rejection *state.Rejection
		if errors.As(err, &rejection) && rejection.Code == "forbidden" {
			return exitRouteResult{stop: "forbidden"}
		}
		return exitRouteResult{retry: "destination"}
	}
	if e.Removed || e.Host == nil {
		return exitRouteResult{stop: "removed"}
	}
	kp, err := a.exitKey(entry.id)
	if err != nil {
		return exitRouteResult{retry: "key_read"}
	}
	allowed, err := parseExitDialAddresses(addresses)
	if err != nil {
		return exitRouteResult{retry: "addresses"}
	}
	fp, _ := exitDialFingerprints(e, kp, allowed)
	if fp != entry.fp {
		return exitRouteResult{stop: "configuration_changed"}
	}
	public, err := exitDialContext(ctx, addresses)
	if err != nil {
		return exitRouteResult{retry: "dial_policy"}
	}
	dial, cancel := context.WithTimeout(public, 10*time.Second)
	c, err := keywire.DialAnonymousRelay(dial, "vandra", candidate, keywire.NetworkID(e.Host.Network), keywire.Key(e.Host.HostKey), kp, e.Share, nil, Domain)
	cancel()
	if err != nil {
		q.missed(ctx, candidate, err)
		q.resetChallenge()
		return exitRouteResult{retry: "dial"}
	}
	go refuseExitQueries(c)
	cl, err := state.NewClient(c, state.ClientOptions{})
	if err == nil {
		_, err = q.probe(ctx, candidate, cl)
	}
	if err != nil {
		_ = c.Close()
		q.resetChallenge()
		return exitRouteResult{retry: "candidate_probe"}
	}
	if !q.better(e.Host.Relays, entry.via, candidate, time.Now()) {
		_ = c.Close()
		return heartbeat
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
		return exitRouteResult{retry: "swap_deferred"}
	}
	entry.closeNow()
	a.watchExit(refresh, replacement, e)
	return exitRouteResult{stop: "switched"}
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
