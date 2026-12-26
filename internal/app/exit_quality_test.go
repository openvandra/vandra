package app

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestExitQuality(t *testing.T) {
	relays := []string{"fast", "steady"}
	now := time.Now()
	for _, spike := range []time.Duration{0, 900 * time.Millisecond} {
		q := new(exitPool).qualityFor([32]byte{})
		for i := range 20 {
			rtt := 20 * time.Millisecond
			if i == 4 {
				rtt = spike
			}
			q.record("fast", now, rtt)
			q.record("steady", now, 80*time.Millisecond)
		}
		if q.preferred(relays, now) != "steady" || q.better(relays, "fast", "steady", now) || !q.better(relays, "fast", "steady", now.Add(exitHeartbeat)) {
			t.Fatal("loss or jitter should favor the stable path after confirmation")
		}
		q.switched = now
		for range 20 {
			q.record("fast", now, 10*time.Millisecond)
			q.record("steady", now, time.Second)
		}
		for range 2 {
			if q.better(relays, "steady", "fast", now.Add(30*time.Second)) {
				t.Fatal("switched during cooldown")
			}
		}
		for range 20 {
			q.record("steady", now, 40*time.Millisecond)
		}
		for range 2 {
			if q.better(relays, "steady", "fast", now.Add(2*time.Minute)) {
				t.Fatal("small differences should not move a connection")
			}
		}
		if q.preferred(relays, now.Add(exitHistory+time.Second)) != "" {
			t.Fatal("expired history still influenced the dial")
		}
	}
}

func twoRelayExit(t *testing.T, onReach func()) (*exitFixture, *fixture, *apppb.Provider) {
	t.Helper()
	relay, err := keywire.NewRelay(keywire.RelayConfig{Domain: Domain})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(relay)
	t.Cleanup(func() { _ = relay.Close(); server.Close() })
	extra := "ws" + strings.TrimPrefix(server.URL, "http")
	f := exitHostWithRelays(t, []string{extra})
	f.eventually("both relays ready", func() bool {
		n := 0
		for _, r := range f.net.RelayStatus() {
			if r.Connected {
				n++
			}
		}
		return n == 2
	})
	f.offer.Endpoints = nil
	f.offer.Relays = []string{f.relayURL, extra}
	f.host.current.Load().Reach = func() (*apppb.ExitOffer, error) {
		if onReach != nil {
			onReach()
		}
		return f.offer, nil
	}
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	a := asking.app
	t.Cleanup(a.closeExitConns)
	return f, asking, addRouterExit(t, f, asking)
}

func testExitRelaySwitch(t *testing.T, impair func(string)) {
	t.Helper()
	f, asking, provider := twoRelayExit(t, nil)
	extra := f.offer.Relays[1]
	a := asking.app
	id := provider.ExitId
	var got exitAnswer
	done := heldRun(t, f, asking, provider, &got)
	pool := &a.exitPool
	pool.mu.Lock()
	old := pool.conns[id]
	pool.mu.Unlock()
	if old == nil || old.via == "" {
		t.Fatal("missing pooled relay")
	}
	candidate := extra
	if old.via == extra {
		candidate = f.relayURL
	}
	q := pool.qualityFor(old.fp)
	check := func() bool { return a.checkExitRoute(asking.ctx, old, q, candidate).stop == "" }
	drainExitConnections(f)
	if impair != nil {
		impair(old.via)
		// Let the production ticker fire while the turn is still active.
		select {
		case <-old.conn.Done():
			t.Fatal("closed while the turn was active")
		case <-time.After(exitHeartbeat + 8*time.Second):
		}
	} else {
		for range 4 {
			q.record(old.via, time.Now(), time.Second)
		}
		for range 3 {
			if !check() || connDone(old.conn) {
				t.Fatal("interrupted active turn")
			}
		}
	}
	if len(drainExitConnections(f)) != 0 {
		t.Fatal("monitor used a guest slot during an active turn")
	}
	close(f.app.agent("gate").(*caller).hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if text, failed := got.text(); failed || strings.Count(text, "hold") != 1 {
		t.Fatalf("in-flight answer %q, failed %v", text, failed)
	}
	if !check() || len(drainExitConnections(f)) != 0 {
		t.Fatal("did not allow delivery confirmation to drain")
	}
	if impair != nil {
		select {
		case <-old.conn.Done():
		case <-time.After(5 * exitHeartbeat):
			t.Fatal("monitor did not replace the impaired route")
		}
	} else {
		pool.mu.Lock()
		old.idleSince = time.Now().Add(-time.Minute)
		pool.mu.Unlock()
		// A temporary key read failure must skip the dial without retiring the monitor.
		path := a.exitKeyPath(id)
		if err := os.Rename(path, path+".away"); err != nil {
			t.Fatal(err)
		}
		result := a.checkExitRoute(asking.ctx, old, q, candidate)
		if err := os.Rename(path+".away", path); err != nil {
			t.Fatal(err)
		}
		if result.stop != "" || result.retry == "" || connDone(old.conn) || len(drainExitConnections(f)) != 0 {
			t.Fatal("monitor stopped or dialed while the key was unavailable")
		}
		for range 3 {
			if !check() {
				break
			}
		}
		if !connDone(old.conn) {
			t.Fatal("did not move the idle connection")
		}
	}
	// A truncated acknowledgement leaves the old answer cached on the
	// lender. An identical request would then bypass the engine.
	var second exitAnswer
	if err := a.answerBridge(asking.ctx, provider, "", exitTurn("hold"), second.send); err != nil {
		t.Fatal(err)
	}
	if f.app.agent("gate").(*caller).served.Load() != 2 {
		t.Fatal("lender kept the delivered answer across a switch")
	}
	lease, err := a.acquireExit(asking.ctx, id)
	if err != nil {
		t.Fatal(err)
	}

	if !lease.reused || lease.via != candidate {
		t.Fatal("new lease did not reuse the healthier path")
	}
	if _, err := lease.client.Query(asking.ctx, enginesQuery, nil); err != nil {
		t.Fatal(err)
	}
	lease.release()
	a.closeExitConn(id)
	fresh, err := a.acquireExit(asking.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	fresh.release()
	if fresh.via != candidate {
		t.Fatal("redial forgot recent path quality")
	}
	pool.mu.Lock()
	current := pool.conns[id]
	current.idleSince = time.Now().Add(-time.Minute)
	pool.mu.Unlock()
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error { return saveExitDialAddresses(tx, id, nil) }); err != nil {
		t.Fatal(err)
	}
	q = new(exitPool).qualityFor(current.fp)
	q.record(current.via, time.Now(), time.Second)
	if a.checkExitRoute(asking.ctx, current, q, old.via).stop == "" {
		t.Fatal("monitor continued after dial policy changed")
	}
}

func TestExitRelaySwitch(t *testing.T) { testExitRelaySwitch(t, nil) }

func TestExitMonitorBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var checks []time.Time
		done := make(chan struct{})
		go func() {
			defer close(done)
			runExitMonitor(ctx, 0, func() (int, exitRouteResult) {
				checks = append(checks, time.Now())
				if len(checks) == 7 {
					return 1, exitRouteResult{}
				}
				return 1, exitRouteResult{retry: "dial"}
			})
		}()
		time.Sleep(90 * time.Second)
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("monitor did not cancel during backoff")
		}
		if len(checks) < 9 {
			t.Fatalf("only %d checks after repeated failures", len(checks))
		}
		for i, want := range []time.Duration{1, 2, 4, 8, 15, 15} {
			if delay := checks[i+1].Sub(checks[i]); delay != want*time.Second {
				t.Fatalf("retry %d delayed by %v", i+1, delay)
			}
		}
		if checks[7].Sub(checks[6]) < exitHeartbeat || checks[8].Sub(checks[7]) != time.Second {
			t.Fatal("successful check did not reset backoff")
		}
	})
}

func TestExitRelayCompetition(t *testing.T) {
	relays := []string{"one", "two"}
	q := new(exitPool).qualityFor([32]byte{})
	now := time.Now()
	for _, via := range relays {
		for range 20 {
			q.record(via, now, 0)
		}
	}
	if q.preferred(relays, now) != "" {
		t.Fatal("all paths failed but one received a head start")
	}
	for i := range 6 {
		for range 20 {
			q.record("one", now, 100*time.Millisecond)
			q.record("two", now, time.Duration(49+i%2*2)*time.Millisecond)
		}
		if q.better(relays, "one", "two", now) {
			t.Fatal("switched while improvement oscillated around threshold")
		}
	}
}

func TestExitSwapRechecksIdle(t *testing.T) {
	for _, scenario := range []string{"borrow", "close", "resume"} {
		t.Run(scenario, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var remaining atomic.Int32
			f, asking, provider := twoRelayExit(t, func() {
				if remaining.Add(-1) == 0 {
					close(entered)
					select {
					case <-release:
					case <-t.Context().Done():
					}
				}
			})
			id := provider.ExitId
			a := asking.app
			lease, err := a.acquireExit(asking.ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			lease.release()
			p := &a.exitPool
			p.mu.Lock()
			old := p.conns[id]
			old.idleSince = time.Now().Add(-time.Minute)
			p.mu.Unlock()
			candidate := f.offer.Relays[0]
			if old.via == candidate {
				candidate = f.offer.Relays[1]
			}
			q := old.quality
			for range 4 {
				q.record(old.via, time.Now(), time.Second)
				q.record(candidate, time.Now(), time.Millisecond)
			}
			if q.better(f.offer.Relays, old.via, candidate, time.Now()) {
				t.Fatal("switched without confirmation")
			}
			// Block the candidate heartbeat after the incumbent's query returns.
			remaining.Store(2)
			done := make(chan struct{})
			go func() { defer close(done); a.checkExitRoute(asking.ctx, old, q, candidate) }()
			select {
			case <-entered:
			case <-asking.ctx.Done():
				t.Fatal("probe did not start")
			}
			if p.beginProbe(old) {
				t.Fatal("admitted two concurrent probes")
			}
			var current *exitLease
			switch scenario {
			case "close":
				a.closeExitConn(id)
			case "resume":
				lease.evict()
				fallthrough
			case "borrow":
				current, err = a.acquireExit(asking.ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				defer current.release()
			}
			close(release)
			<-done
			p.mu.Lock()
			pooled := p.conns[id]
			p.mu.Unlock()
			if current == nil {
				if pooled != nil {
					t.Fatal("revived a removed connection")
				}
			} else {
				if pooled == nil || pooled.client != current.client {
					t.Fatal("replaced a newly leased connection")
				}
				if _, err := current.client.Query(asking.ctx, enginesQuery, nil); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestExitTransitDiscountsGeneration(t *testing.T) {
	q := new(exitPool).qualityFor([32]byte{})
	lease := exitLease{quality: q, via: "one"}
	relays := []string{"one", "two"}
	for range 20 {
		q.record("two", time.Now(), 100*time.Millisecond)
		lease.recordTransit(30*time.Second+20*time.Millisecond, (30 * time.Second).Microseconds())
	}
	if q.preferred(relays, time.Now()) != "one" {
		t.Fatal("charged generation time to the relay")
	}
	lease.recordTransit(35*time.Second, (5 * time.Second).Microseconds())
	if q.preferred(relays, time.Now()) != "two" {
		t.Fatal("missed a stalled answer on an otherwise fast path")
	}
}

func TestExitProbeFailureCannotWin(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	f.offer.Endpoints = nil
	f.offer.Relays = []string{f.relayURL}
	f.host.current.Load().Reach = func() (*apppb.ExitOffer, error) { return nil, &state.Rejection{Code: "busy"} }
	q := new(exitPool).qualityFor([32]byte{})
	c, _, err := dialExitRanked(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t), q)
	if c != nil || err == nil {
		t.Fatal("relay won despite failed heartbeat")
	}
	if len(q.samples[f.relayURL]) != 0 {
		t.Fatal("capacity refusal counted as loss")
	}
	ctx, cancel := context.WithDeadline(f.ctx, time.Now().Add(-time.Second))
	defer cancel()
	for range 2 {
		q.missed(ctx, f.relayURL, ctx.Err())
	}
	if _, ok := q.score(f.relayURL, time.Now()); !ok {
		t.Fatal("deadline misses ignored")
	}
}

func TestExitCancelBeforeSwitch(t *testing.T) {
	f, asking, provider := twoRelayExit(t, nil)
	engine := &gatedExitEngine{caller: f.app.agent("gate").(*caller), gate: make(chan struct{}), stopped: make(chan struct{})}
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic gated engine", Agent: engine}, "")
	ctx, cancel := context.WithCancel(asking.ctx)
	defer cancel()
	var text strings.Builder
	_ = asking.app.answerBridge(ctx, provider, "", exitTurn("cancel"), collect(&text, cancel))
	a := asking.app
	p := &a.exitPool
	p.mu.Lock()
	old := p.conns[provider.ExitId]
	p.mu.Unlock()
	if old == nil || p.beginProbe(old) {
		t.Fatal("missing cancellation grace period")
	}
	select {
	case <-engine.stopped:
	case <-asking.ctx.Done():
		t.Fatal("cancellation never reached the lender")
	}
	candidate := f.offer.Relays[0]
	if old.via == candidate {
		candidate = f.offer.Relays[1]
	}
	p.mu.Lock()
	old.idleSince = time.Now().Add(-time.Minute)
	p.mu.Unlock()
	old.quality.record(old.via, time.Now(), time.Second)
	for range 3 {
		if a.checkExitRoute(asking.ctx, old, old.quality, candidate).stop != "" {
			break
		}
	}
	if !connDone(old.conn) || a.exitEntry(provider.ExitId).via != candidate {
		t.Fatal("failed to switch after cancellation drained")
	}
}

// Address refresh is best effort when no alternative can win a race.
func TestExitSingleRelaySurvivesBusyAddressQuery(t *testing.T) {
	f := exitHost(t)
	f.eventually("Exit registers at its only relay", func() bool {
		relays := f.net.RelayStatus()
		return len(relays) == 1 && relays[0].Connected
	})
	f.offer.Endpoints = nil
	f.offer.Relays = []string{f.relayURL}
	f.host.current.Load().Reach = func() (*apppb.ExitOffer, error) { return nil, &state.Rejection{Code: "busy"} }
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	t.Cleanup(asking.app.closeExitConns)
	provider := addRouterExit(t, f, asking)
	for range 2 {
		var got exitAnswer
		if err := asking.app.answerBridge(asking.ctx, provider, "", exitTurn("single"), got.send); err != nil {
			t.Fatal(err)
		}
		if text, failed := got.text(); failed || !strings.Contains(text, "single") {
			t.Fatalf("single relay answer %q, failed %v", text, failed)
		}
	}
}
