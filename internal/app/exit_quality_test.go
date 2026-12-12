package app

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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

func testExitRelaySwitch(t *testing.T, impair func(string)) {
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
	f.host.current.Load().Reach = func() (*apppb.ExitOffer, error) { return f.offer, nil }
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	a := asking.app
	t.Cleanup(a.closeExitConns)
	provider := addRouterExit(t, f, asking)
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
	check := func() bool { return a.checkExitRoute(asking.ctx, old, q, candidate) }
	drainExitConnections(f)
	if impair != nil {
		impair(old.via)
		// Exercise the production ticker and allow three complete rounds.
		select {
		case <-old.conn.Done():
			t.Fatal("closed while the turn was active")
		case <-time.After(exitHeartbeat + 5*time.Second):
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
	if a.checkExitRoute(asking.ctx, current, q, old.via) {
		t.Fatal("monitor continued after dial policy changed")
	}
}

func TestExitRelaySwitch(t *testing.T) { testExitRelaySwitch(t, nil) }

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
	a := &App{}
	p := &a.exitPool
	now := time.Now()
	old := &exitPoolEntry{id: "a", idleSince: now.Add(-time.Minute), idleUntil: now.Add(time.Minute)}
	p.conns = map[string]*exitPoolEntry{"a": old}
	if !p.beginProbe(old) {
		t.Fatal("could not start idle probe")
	}
	defer p.endProbe()
	if p.beginProbe(old) {
		t.Fatal("admitted a second background dial")
	}
	q := p.qualityFor(old.fp)
	// A lease arriving while a candidate handshakes takes priority.
	p.mu.Lock()
	old.refs++
	p.mu.Unlock()
	if a.swapIdleExit(old, nil, q) {
		t.Fatal("swapped a newly borrowed connection")
	}
	p.mu.Lock()
	delete(p.conns, old.id)
	old.refs--
	p.mu.Unlock()
	if a.swapIdleExit(old, nil, q) {
		t.Fatal("revived a removed connection")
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
