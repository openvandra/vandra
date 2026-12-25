package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestExitDialBoundsConcurrencyAndOverallDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var active, peak atomic.Int32
		attempts := make([]exitDialAttempt, 16)
		for i := range attempts {
			attempts[i] = func(ctx context.Context) (*keywire.Conn, error) {
				current := active.Add(1)
				for old := peak.Load(); current > old && !peak.CompareAndSwap(old, current); old = peak.Load() {
				}
				defer active.Add(-1)
				<-ctx.Done()
				return nil, ctx.Err()
			}
		}
		before := time.Now()
		_, err := raceExit(t.Context(), attempts[:8], attempts[8:])
		if err == nil || time.Since(before) > 20*time.Second || peak.Load() != 4 {
			t.Fatalf("unbounded dial: %v, %v, %d", err, time.Since(before), peak.Load())
		}
		synctest.Wait()
		if active.Load() != 0 {
			t.Fatal("attempts survived deadline")
		}
	})
}

func TestExitDialTimeoutPreservesRealFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		refused := errors.New("synthetic connection refused")
		attempts := []exitDialAttempt{func(context.Context) (*keywire.Conn, error) { return nil, refused }}
		for range 15 {
			attempts = append(attempts, func(ctx context.Context) (*keywire.Conn, error) { <-ctx.Done(); return nil, ctx.Err() })
		}
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		_, err := raceExit(ctx, attempts, nil)
		if !errors.Is(err, refused) {
			t.Fatalf("lost actual dial failure: %v", err)
		}
	})
}

func TestExitDialDirectPathIsNotQueuedBehindHangingRelays(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	release := make(chan struct{})
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer relay.Close()
	defer close(release)
	offer := proto.Clone(f.offer).(*apppb.ExitOffer)
	for i := range 15 {
		offer.Relays = append(offer.Relays, fmt.Sprintf("%s/relay-%d", strings.Replace(relay.URL, "http://", "ws://", 1), i))
	}
	ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
	defer cancel()
	addresses := append(f.dialAddresses(t), exitTestAddresses(t, relay.URL)...)
	c, err := dialExit(ctx, offer, kp, share, nil, addresses)
	if err != nil {
		t.Fatalf("direct Exit path blocked by relays: %v", err)
	}
	defer func() { _ = c.Close() }()
}

func TestExitDialCancellationRemainsCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failed := make(chan struct{})
		attempts := []exitDialAttempt{func(context.Context) (*keywire.Conn, error) {
			close(failed)
			return nil, errors.New("synthetic refused")
		}, func(ctx context.Context) (*keywire.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { _, err := raceExit(ctx, attempts, nil); done <- err }()
		<-failed
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("lost cancellation: %v", err)
		}
	})
}

func TestExitDialKindsCannotQueueBehindEachOther(t *testing.T) {
	for _, slowDirect := range []bool{true, false} {
		t.Run(fmt.Sprintf("slow-direct-%v", slowDirect), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := make(chan struct{}, 2)
				slow := make([]exitDialAttempt, 12)
				for i := range slow {
					slow[i] = func(ctx context.Context) (*keywire.Conn, error) {
						started <- struct{}{}
						<-ctx.Done()
						return nil, ctx.Err()
					}
				}
				want := &keywire.Conn{}
				fast := []exitDialAttempt{func(context.Context) (*keywire.Conn, error) { <-started; <-started; return want, nil }}
				direct, relays := slow, fast
				if !slowDirect {
					direct, relays = fast, slow
				}
				before := time.Now()
				got, err := raceExit(t.Context(), direct, relays)
				if err != nil || got != want || time.Since(before) != 0 {
					t.Fatalf("kind queued: %v %v", err, time.Since(before))
				}
				synctest.Wait()
			})
		})
	}
}

func TestExitDialClosesLateLosingHandshake(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	winner, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = winner.Close() }()
	loser, err := dialExit(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = loser.Close() }()
	started := make(chan struct{})
	direct := []exitDialAttempt{func(context.Context) (*keywire.Conn, error) { <-started; return winner, nil }}
	relays := []exitDialAttempt{func(ctx context.Context) (*keywire.Conn, error) { close(started); <-ctx.Done(); return loser, nil }}
	got, err := raceExit(f.ctx, direct, relays)
	if err != nil || got != winner {
		t.Fatalf("wrong winner: %v", err)
	}
	select {
	case <-loser.Done():
	case <-time.After(time.Second):
		t.Fatal("losing handshake stayed open")
	}
	select {
	case <-winner.Done():
		t.Fatal("winner was closed")
	default:
	}
}

func TestExitDialRelayAllowsTenSecondHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		want := &keywire.Conn{}
		relay := func(ctx context.Context) (*keywire.Conn, error) {
			select {
			case <-time.After(6 * time.Second):
				return want, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		direct := func(context.Context) (*keywire.Conn, error) { return nil, errors.New("synthetic refused") }
		before := time.Now()
		got, err := raceExit(t.Context(), []exitDialAttempt{direct}, []exitDialAttempt{relay})
		if err != nil || got != want || time.Since(before) != 6*time.Second {
			t.Fatalf("relay handshake interrupted: %v after %v", err, time.Since(before))
		}
	})
}

// A connection says the relay it went through, and none when direct, for
// the Network map to draw it where it goes.
func TestExitDialSaysItsRelay(t *testing.T) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	relayed := proto.Clone(f.offer).(*apppb.ExitOffer)
	relayed.Endpoints, relayed.Relays = nil, []string{f.relayURL}
	c, via, err := dialExitVia(f.ctx, relayed, kp, share, nil, exitTestAddresses(t, f.relayURL))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if via != f.relayURL {
		t.Fatalf("relayed connection said %q", via)
	}
	c, via, err = dialExitVia(f.ctx, f.offer, kp, share, nil, f.dialAddresses(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if via != "" {
		t.Fatalf("direct connection said %q", via)
	}
}
