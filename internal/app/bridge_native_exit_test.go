package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type checkpointExitEngine struct {
	*caller
	live atomic.Bool
	seen chan *apppb.BridgeTurn
}

func (e *checkpointExitEngine) Serve(_ context.Context, _ BridgeCaller, _ *Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	e.seen <- proto.CloneOf(turn)
	if !e.live.Load() && len(turn.GetNative().GetData()) == 0 {
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_NativeNeeded{NativeNeeded: &apppb.BridgeNativeNeeded{}}})
	}
	e.live.Store(true)
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
}

func TestExitNativeCheckpointNegotiatesBeforeAnswer(t *testing.T) {
	host := exitHost(t)
	engine := &checkpointExitEngine{caller: host.app.agent("gate").(*caller), seen: make(chan *apppb.BridgeTurn, 3)}
	host.app.gens.register(Offered{ID: "gate", Name: "Synthetic checkpoint engine", Agent: engine}, "")
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	provider := addRouterExit(t, host, asking)
	turn := &apppb.BridgeTurn{Conversation: "synthetic-checkpoint", Model: "synthetic-model", Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}}
	conversation, target := nativeKeys(provider, "", turn)
	blob := &apppb.BridgeNative{Data: []byte("synthetic checkpoint"), Binding: []byte("opaque binding"), Mac: make([]byte, 32)}
	if err := asking.app.nativeStore().save(nativeRecord{Conversation: conversation, Target: target, Used: time.Now(), Native: blob}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		stops := 0
		if err := asking.app.answerBridge(asking.ctx, provider, "", turn, func(e *apppb.BridgeEvent) error {
			if e.GetNativeNeeded() != nil {
				t.Error("checkpoint request reached the agent")
			}
			if e.GetError() != nil {
				t.Errorf("answer: %v", e.GetError())
			}
			if e.GetStop() != nil {
				stops++
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if stops != 1 {
			t.Fatalf("stops: %d", stops)
		}
	}
	first, second, live := <-engine.seen, <-engine.seen, <-engine.seen
	if len(first.GetNative().GetData()) != 0 || !proto.Equal(second.Native, blob) || len(live.GetNative().GetData()) != 0 {
		t.Fatal("checkpoint bytes sent outside the one requested resend")
	}
	first.Native = nil
	second.Native = nil
	if !proto.Equal(first, second) {
		t.Fatal("resend changed the conversation")
	}
}
