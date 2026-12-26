package app

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestIdleTokenStopSparesWokenTurn(t *testing.T) {
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			w := &wakes{}
			f := newFixtureWith(t, func(g *gate) Agent {
				w.gate = g
				return struct {
					*wakes
					Stopping
				}{w, stopGate{gate: g, calls: make(chan string, 1), turning: new(atomic.Int32)}}
			})
			create(f)
			_, tok := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)
			f.eventually("wake callback installed", func() bool {
				w.mu.Lock()
				defer w.mu.Unlock()
				return w.woke != nil
			})
			// Hold the transaction so step cannot record the wake until the
			// stop has been checked, regardless of which came first.
			err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				if when == "before" {
					w.wake()
				}
				err := f.app.stopProcess(withToken(f.ctx, tok), state.Call{
					Tx: tx, Peer: keywire.Peer{Key: tokenPeerKey(tok.GetId())},
					Payload: mustMarshal(&apppb.StopSession{SessionId: sid}),
				})
				if when == "after" {
					w.wake()
				}
				return err
			})
			if when == "before" {
				var refusal *state.Rejection
				if !errors.As(err, &refusal) || refusal.Code != "running" {
					t.Fatalf("stop of awake process: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			f.started("woken")
			if f.app.stopAsked(sid) {
				t.Fatal("stop still pending after wake")
			}
			f.agent.release <- nil
			f.waitIdle(sid)
			if got := f.lastTurn(sid); got != "TURN_STATUS_COMPLETED" {
				t.Fatalf("woken turn: %s", got)
			}
		})
	}
}
