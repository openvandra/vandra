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
		for i := range 10 {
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
	if impair != nil {
		impair(old.via)
		// Exercise the production ticker and allow three complete rounds.
		select {
		case <-old.conn.Done():
			t.Fatal("closed while the turn was active")
		case <-time.After(3*exitHeartbeat + 5*time.Second):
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
	close(f.app.agent("gate").(*caller).hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if text, failed := got.text(); failed || strings.Count(text, "hold") != 1 {
		t.Fatalf("in-flight answer %q, failed %v", text, failed)
	}
	if impair != nil {
		select {
		case <-old.conn.Done():
		case <-time.After(3 * exitHeartbeat):
			t.Fatal("monitor did not replace the impaired route")
		}
	} else if check() || !connDone(old.conn) {
		t.Fatal("did not move the idle connection")
	}
	lease, err := a.acquireExit(asking.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.release()
	if !lease.reused || lease.via != candidate {
		t.Fatal("new lease did not reuse the healthier path")
	}
	if _, err := lease.client.Query(asking.ctx, enginesQuery, nil); err != nil {
		t.Fatal(err)
	}
	a.closeExitConn(id)
	fresh, err := a.acquireExit(asking.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.release()
	if fresh.via != candidate {
		t.Fatal("redial forgot recent path quality")
	}
	pool.mu.Lock()
	current := pool.conns[id]
	pool.mu.Unlock()
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error { return saveExitDialAddresses(tx, id, nil) }); err != nil {
		t.Fatal(err)
	}
	if a.checkExitRoute(asking.ctx, current, q, old.via) {
		t.Fatal("monitor continued after dial policy changed")
	}
}

func TestExitRelaySwitch(t *testing.T) { testExitRelaySwitch(t, nil) }
