package app

import (
	"context"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type waitingExitEngine struct {
	*caller
	started, stopped chan struct{}
}

func (e *waitingExitEngine) Serve(ctx context.Context, _ BridgeCaller, _ *Provider, _ *apppb.BridgeTurn, _ func(*apppb.BridgeEvent) error) error {
	close(e.started)
	<-ctx.Done()
	close(e.stopped)
	return ctx.Err()
}

func TestExitGrantEndCancelsTransportTurn(t *testing.T) {
	for _, mode := range []string{"revoke", "expiry", "off"} {
		t.Run(mode, func(t *testing.T) {
			f := exitHost(t)
			kp, share, peer := f.redeem(t)
			engine := &waitingExitEngine{f.app.agent("gate").(*caller), make(chan struct{}), make(chan struct{})}
			f.app.gens.register(Offered{ID: "gate", Name: "Synthetic waiting engine", Agent: engine}, "")
			cl := f.client(t, kp, share)
			if mode == "expiry" {
				f.change(t, peer, func(g *apppb.ExitGrant) { g.ExpiresMs = time.Now().Add(200 * time.Millisecond).UnixMilli() })
			}
			result := make(chan error, 1)
			go func() {
				result <- exchangeBridge(f.ctx, cl, &apppb.EngineOpen{Agent: "gate"}, nil, &apppb.BridgeTurn{}, func(*apppb.BridgeEvent) error { return nil }, func(err error) error { return err })
			}()
			select {
			case <-engine.started:
			case <-time.After(time.Second):
				t.Fatal("engine never started")
			}
			if mode == "revoke" {
				b, _ := proto.Marshal(&apppb.RevokeExitGrant{Id: peer.Guest.Share[:]})
				_, err := (exitGrantQuery{f.app, "exit.revoke"}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, b)
				if err != nil {
					t.Fatal(err)
				}
			}
			if mode == "off" {
				if err := f.app.setExitParticipation(f.ctx, true); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-engine.stopped:
			case <-time.After(time.Second):
				t.Fatal("in-flight host engine survived grant end")
			}
			select {
			case err := <-result:
				mustRefuseExit(t, err)
			case <-time.After(time.Second):
				t.Fatal("caller stream survived grant end")
			}
			if mode == "off" {
				if err := f.app.setExitParticipation(f.ctx, false); err != nil {
					t.Fatal(err)
				}
				restored := f.client(t, kp, share)
				if _, err := restored.Query(f.ctx, enginesQuery, nil); err != nil {
					t.Fatalf("retained grant did not reconnect: %v", err)
				}
			}
		})
	}
}
