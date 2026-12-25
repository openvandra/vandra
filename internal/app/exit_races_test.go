package app

import (
	"context"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
)

func TestExitOfferTransportRacesAndForgery(t *testing.T) {
	for _, mode := range []string{"forged token", "wrong signing key", "simultaneous"} {
		t.Run(mode, func(t *testing.T) {
			f := exitHost(t)
			keys := make([]keywire.Keypair, 2)
			conns := make([]*keywire.Conn, 2)
			for i := range keys {
				keys[i], _ = keywire.GenerateKeypair()
				c, err := dialExit(f.ctx, f.offer, keys[i], f.offer.Invite, f.private, f.dialAddresses(t))
				if err != nil {
					t.Fatal(err)
				}
				conns[i] = c
				defer func() { _ = c.Close() }()
			}
			offer := append([]byte(nil), f.offer.Invite...)
			private := append([]byte(nil), f.private...)
			switch mode {
			case "forged token":
				offer[len(offer)-1] ^= 1
			case "wrong signing key":
				private[0] ^= 1
			}
			start := make(chan struct{})
			results := make(chan error, 2)
			for _, c := range conns {
				go func() { <-start; _, err := c.AcceptInvite(f.ctx, offer, private, nil, nil); results <- err }()
			}
			close(start)
			successes := 0
			for range conns {
				if <-results == nil {
					successes++
				}
			}
			want := 0
			if mode == "simultaneous" {
				want = 1
			}
			if successes != want {
				t.Fatalf("redemptions=%d, want %d", successes, want)
			}
		})
	}
}

func TestExitRevokeRacesTurnAndReconnect(t *testing.T) {
	f := exitHost(t)
	kp, share, peer := f.redeem(t)
	first, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		ctx, finish, err := f.host.Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
		if err == nil {
			defer finish(nil)
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
				t.Error("racing turn survived revoke")
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		c, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
		if err == nil {
			defer func() { _ = c.Close() }()
			select {
			case <-c.Done():
			case <-time.After(time.Second):
				t.Error("racing connection survived revoke")
			}
		}
	}()
	close(start)
	err = f.host.current.Load().Revoke(hexShare(peer.Guest.Share))
	if err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	select {
	case <-first.Done():
	case <-time.After(time.Second):
		t.Fatal("existing connection survived revoke")
	}
	for range 3 {
		c, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
		if c != nil {
			_ = c.Close()
		}
		mustRefuseExit(t, err)
	}
}

func TestExitExactExpiryBoundary(t *testing.T) {
	f := exitHost(t)
	kp, _, peer := f.redeem(t)
	deadline := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	f.change(t, peer, func(g *apppb.ExitGrant) { g.ExpiresMs = deadline.UnixMilli() })
	// The persisted millisecond is exclusive, including sub-millisecond times.
	for _, delta := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
		g := &apppb.ExitGrant{Caller: kp.Public[:], ExpiresMs: deadline.UnixMilli()}
		if exit.ActiveGrant(g, deadline.Add(delta)) != (delta < 0) {
			t.Fatalf("expiry boundary at %s", delta)
		}
	}
	f.change(t, peer, func(g *apppb.ExitGrant) { g.ExpiresMs = time.Now().UnixMilli() })
	_, _, ok := f.host.Admit(peer.Guest.Share, keywire.Grantee{ID: [32]byte(kp.Public), Anonymous: true})
	if ok {
		t.Fatal("admitted at expiry")
	}
	_, _, err := f.host.Begin(context.Background(), peer, &apppb.EngineOpen{Agent: "gate"})
	mustRefuseExit(t, err)
}

func TestExitConnectionSlotsRecover(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	var conns []*keywire.Conn
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for range keywire.DefaultLimits().GuestConnsPerNetwork {
		c, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
		if err != nil {
			t.Fatal(err)
		}
		cl, _ := state.NewClient(c, state.ClientOptions{})
		if _, err := cl.Query(f.ctx, enginesQuery, nil); err != nil {
			_ = c.Close()
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	c, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
	if c != nil {
		cl, _ := state.NewClient(c, state.ClientOptions{})
		_, err = cl.Query(f.ctx, enginesQuery, nil)
		_ = c.Close()
	}
	mustRefuseExit(t, err)
	_ = conns[0].Close()
	f.eventually("connection slot recovery", func() bool {
		c, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
		if err != nil {
			return false
		}
		cl, _ := state.NewClient(c, state.ClientOptions{})
		_, err = cl.Query(f.ctx, enginesQuery, nil)
		_ = c.Close()
		return err == nil
	})
}
