package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// barrierExitEngine holds every turn until target turns are running at once,
// proving the Exit serves them concurrently rather than serially.
type barrierExitEngine struct {
	*caller
	target  int32
	arrived atomic.Int32
	ready   chan struct{}
	once    sync.Once
}

func (e *barrierExitEngine) Serve(ctx context.Context, _ BridgeCaller, _ *Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if e.arrived.Add(1) >= e.target {
		e.once.Do(func() { close(e.ready) })
	}
	select {
	case <-e.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	prompt := ""
	if len(turn.Items) > 0 {
		prompt = turn.Items[0].GetUser()
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "ok:" + prompt}}); err != nil {
		return err
	}
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
}

func drainExitConnections(f *exitFixture) []*keywire.Conn {
	var out []*keywire.Conn
	for {
		select {
		case c := <-f.connections:
			out = append(out, c)
		default:
			return out
		}
	}
}

// More simultaneous borrowed turns than keywire's GuestConnsPerNetwork limit
// multiplex over one pooled connection instead of failing with link_lost.
func TestExitPoolMultiplexesBeyondGuestConnLimit(t *testing.T) {
	f := exitHost(t)
	total := keywire.DefaultLimits().GuestConnsPerNetwork + 4
	engine := &barrierExitEngine{
		caller: f.app.agent("gate").(*caller),
		target: int32(total),
		ready:  make(chan struct{}),
	}
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic barrier engine", Agent: engine}, "")

	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	drainExitConnections(f)

	var wg sync.WaitGroup
	errs := make(chan error, total)
	for i := range total {
		wg.Add(1)
		go func() {
			defer wg.Done()
			want := fmt.Sprintf("turn-%d", i)
			var got exitAnswer
			if err := asking.app.answerBridge(asking.ctx, p, "", exitTurn(want), got.send); err != nil {
				errs <- fmt.Errorf("%s: %w", want, err)
				return
			}
			text, failed := got.text()
			if failed || text != "ok:"+want {
				errs <- fmt.Errorf("%s: got %q failed=%v", want, text, failed)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	conns := drainExitConnections(f)
	if len(conns) != 1 {
		t.Fatalf("opened %d Exit connections for %d concurrent turns, want 1", len(conns), total)
	}
}

// Concurrent cold callers share a single dial, and cancelling one caller does
// not abort the dial for the remaining waiters.
func TestExitPoolCoalescedDialIsolatesCallerCancellation(t *testing.T) {
	f := exitHost(t)
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	var dials atomic.Int32
	gated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		f.net.ServeHTTP(w, r)
	}))
	t.Cleanup(gated.Close)

	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	t.Cleanup(asking.app.closeExitConns)
	p := addRouterExit(t, f, asking)
	asking.stop()
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
		e, err := loadExit(tx, p.ExitId)
		if err != nil {
			return err
		}
		e.Host.Endpoints = []string{gated.URL}
		e.Host.Relays = nil
		if err := saveExitDialAddresses(tx, e.Id, exitTestAddresses(t, gated.URL)); err != nil {
			return err
		}
		return asking.app.saveExit(tx, e, nil)
	}); err != nil {
		t.Fatal(err)
	}

	ctx1, cancel1 := context.WithCancel(asking.ctx)
	defer cancel1()
	err1 := make(chan error, 1)
	err2 := make(chan error, 1)
	go func() {
		_, closeConn, err := asking.app.exitClient(ctx1, p.ExitId)
		if err == nil {
			closeConn()
		}
		err1 <- err
	}()
	go func() {
		cl, closeConn, err := asking.app.exitClient(asking.ctx, p.ExitId)
		if err == nil {
			_, err = cl.Query(asking.ctx, enginesQuery, nil)
			closeConn()
		}
		err2 <- err
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("dial never reached gated endpoint")
	}
	asking.eventually("both callers share one dial", func() bool {
		asking.app.exitPool.mu.Lock()
		defer asking.app.exitPool.mu.Unlock()
		d := asking.app.exitPool.dialing[p.ExitId]
		return d != nil && d.waiters == 2
	})

	cancel1()
	select {
	case err := <-err1:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled caller got %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled caller blocked on shared dial")
	}

	close(release)
	select {
	case err := <-err2:
		if err != nil {
			t.Fatalf("surviving caller failed after peer cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("surviving caller never completed")
	}
	if got := dials.Load(); got != 1 {
		t.Fatalf("dialed %d times, want 1", got)
	}
}

// A pooled connection dropped between turns or mid-answer is evicted and
// seamlessly replaced by a fresh dial.
func TestExitPoolEvictsBrokenConnectionAndRedials(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	drainExitConnections(f)

	// Warm the pool, then drop the server side of the pooled connection.
	var first exitAnswer
	if err := asking.app.answerBridge(asking.ctx, p, "", exitTurn("warm"), first.send); err != nil {
		t.Fatal(err)
	}
	if text, failed := first.text(); failed || !strings.Contains(text, "warm") {
		t.Fatalf("warm turn: %q failed=%v", text, failed)
	}
	f.cutExitLinks()

	// Next turn must evict the dead connection and redial cleanly.
	var second exitAnswer
	if err := asking.app.answerBridge(asking.ctx, p, "", exitTurn("after-drop"), second.send); err != nil {
		t.Fatal(err)
	}
	if text, failed := second.text(); failed || !strings.Contains(text, "after-drop") {
		t.Fatalf("after-drop turn: %q failed=%v", text, failed)
	}

	// Mid-answer drop must evict the broken pooled conn inside redial and
	// resume, in the slot the dropped link held when all others are taken.
	for range 127 {
		_, finish, err := asking.app.beginExitCall(asking.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer finish()
	}
	engine := &gatedExitEngine{
		caller:  f.app.agent("gate").(*caller),
		gate:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic gated engine", Agent: engine}, "")
	var text strings.Builder
	err := asking.app.answerBridge(asking.ctx, p, "", resumeTurn, collect(&text, func() {
		f.cutExitLinks()
		close(engine.gate)
	}))
	if err != nil || text.String() != "abc." {
		t.Fatalf("resumed answer %q, err %v", text.String(), err)
	}
	if n := engine.served.Load(); n != 1 {
		t.Fatalf("resumed turn ran engine %d times, want 1", n)
	}
}

// Removing an Exit, changing its addresses or dial policy, disabling Exits,
// stopping App.Run, or letting a connection sit idle all close the pooled
// connection and prevent stale reuse.
func TestExitPoolClosesConnectionsOnInvalidationAndIdle(t *testing.T) {
	waitClosed := func(t *testing.T, c *keywire.Conn, why string) {
		t.Helper()
		select {
		case <-c.Done():
		case <-time.After(3 * time.Second):
			t.Fatalf("pooled connection stayed open after %s", why)
		}
	}
	warmConn := func(t *testing.T, f *exitFixture, asking *fixture, id string) *keywire.Conn {
		t.Helper()
		drainExitConnections(f)
		cl, closeConn, err := asking.app.exitClient(asking.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cl.Query(asking.ctx, enginesQuery, nil); err != nil {
			closeConn()
			t.Fatal(err)
		}
		closeConn()
		select {
		case c := <-f.connections:
			return c
		case <-time.After(2 * time.Second):
			t.Fatal("Exit host never saw pooled connection")
			return nil
		}
	}

	t.Run("remove", func(t *testing.T) {
		f := exitHost(t)
		asking, _, _, _ := newNodeFixtures(t, withBridges(t))
		asking.stop()
		p := addRouterExit(t, f, asking)
		c := warmConn(t, f, asking, p.ExitId)
		if err := asking.app.removeExit(asking.ctx, p.ExitId); err != nil {
			t.Fatal(err)
		}
		waitClosed(t, c, "removeExit")
		if _, _, err := asking.app.exitClient(asking.ctx, p.ExitId); rejected(err) != "forbidden" {
			t.Fatalf("removed Exit dial: %v", err)
		}
	})

	t.Run("policy change", func(t *testing.T) {
		f := exitHost(t)
		asking, _, _, _ := newNodeFixtures(t, withBridges(t))
		asking.stop()
		p := addRouterExit(t, f, asking)
		c := warmConn(t, f, asking, p.ExitId)
		// Drop the local loopback exception; reuse must re-evaluate policy and close the old conn.
		if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
			return tx.Delete(sharePrivate, "exit-dial/"+p.ExitId)
		}); err != nil {
			t.Fatal(err)
		}
		if _, closeConn, err := asking.app.exitClient(asking.ctx, p.ExitId); err == nil {
			closeConn()
			t.Fatal("reused pooled connection after local dial exception was removed")
		} else if !strings.Contains(err.Error(), "destination refused") {
			t.Fatalf("expected destination refused, got %v", err)
		}
		waitClosed(t, c, "policy tightening")
	})

	t.Run("share change", func(t *testing.T) {
		f := exitHost(t)
		asking, _, _, _ := newNodeFixtures(t, withBridges(t))
		asking.stop()
		p := addRouterExit(t, f, asking)
		c := warmConn(t, f, asking, p.ExitId)
		// Renewing the Exit share must retire the old pooled conn and dial with the new share.
		var e *apppb.Exit
		if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
			var err error
			e, err = loadExit(tx, p.ExitId)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		tok, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.Now(), Domain)
		if err != nil {
			t.Fatal(err)
		}
		renewed, err := f.net.SignShare(tok.Share, tok.Grantee, tok.Grant, time.Now().Add(48*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
			e, err := loadExit(tx, p.ExitId)
			if err != nil {
				return err
			}
			e.Share = renewed
			return asking.app.saveExit(tx, e, nil)
		}); err != nil {
			t.Fatal(err)
		}
		c2 := warmConn(t, f, asking, p.ExitId)
		waitClosed(t, c, "share change")
		if c2 == c {
			t.Fatal("reused pooled connection after share changed")
		}
	})

	t.Run("participation off", func(t *testing.T) {
		f := exitHost(t)
		asking, _, _, _ := newNodeFixtures(t, withBridges(t))
		asking.stop()
		p := addRouterExit(t, f, asking)
		c := warmConn(t, f, asking, p.ExitId)
		if err := asking.app.setExitParticipation(asking.ctx, true); err != nil {
			t.Fatal(err)
		}
		waitClosed(t, c, "setExitParticipation(off)")
	})

	t.Run("app stop", func(t *testing.T) {
		f := exitHost(t)
		asking, _, _, _ := newNodeFixtures(t, withBridges(t))
		p := addRouterExit(t, f, asking)
		c := warmConn(t, f, asking, p.ExitId)
		asking.stop()
		waitClosed(t, c, "App.Run shutdown")
	})

	t.Run("idle reap", func(t *testing.T) {
		prev := exitConnIdle
		exitConnIdle = 50 * time.Millisecond
		t.Cleanup(func() { exitConnIdle = prev })

		f := exitHost(t)
		asking, _, _, _ := newNodeFixtures(t, withBridges(t))
		asking.stop()
		p := addRouterExit(t, f, asking)
		c := warmConn(t, f, asking, p.ExitId)
		waitClosed(t, c, "idle timeout")

		// After idle reaping, the next caller dials a fresh connection cleanly.
		c2 := warmConn(t, f, asking, p.ExitId)
		if c2 == c {
			t.Fatal("expected a fresh connection after idle reap")
		}
	})
}
