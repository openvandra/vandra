package app

import (
	"context"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type exitObservedIdentity struct{ session, conversation string }
type identityExitEngine struct {
	*caller
	seen chan exitObservedIdentity
}

func (e *identityExitEngine) Serve(_ context.Context, by BridgeCaller, _ *Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	e.seen <- exitObservedIdentity{by.Session, turn.Conversation}
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
}

func TestExitSameCallerRedeemsUnlinkableGrants(t *testing.T) {
	f := exitHost(t)
	seen := make(chan exitObservedIdentity, 4)
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic identity engine", Agent: &identityExitEngine{f.app.agent("gate").(*caller), seen}}, "")
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	ids := map[string]bool{}
	observed := []exitObservedIdentity{}
	for range 2 {
		f.offer = f.offerFor(t, &apppb.ExitEntry{Agent: "gate"})
		if _, err := asking.app.addExit(asking.ctx, &apppb.AddExit{Offer: f.offer, InvitePrivate: f.private}, f.dialAddresses(t)); err != nil {
			t.Fatal(err)
		}
		var added *apppb.Exit
		if err := asking.app.eachEntity(asking.ctx, exits, func(b []byte) {
			e := &apppb.Exit{}
			if proto.Unmarshal(b, e) == nil && !ids[e.Id] {
				added = e
			}
		}); err != nil {
			t.Fatal(err)
		}
		if added == nil {
			t.Fatal("independent grant missing")
		}
		ids[added.Id] = true
		provider := asking.storedProvider(added.Providers[0].Id)
		var first exitObservedIdentity
		for i := range 2 {
			err := asking.app.answerBridge(asking.ctx, provider, sidA, &apppb.BridgeTurn{Conversation: sidA}, func(*apppb.BridgeEvent) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			var identity exitObservedIdentity
			select {
			case identity = <-seen:
			case <-asking.ctx.Done():
				t.Fatal("host did not receive turn")
			}
			network, node := asking.app.self()
			for _, secret := range []string{sidA, asking.app.sessionURI(sidA), uri.Network(network).String(), node.String()} {
				if strings.Contains(identity.session, secret) || strings.Contains(identity.conversation, secret) {
					t.Fatal("host received caller identifier")
				}
			}
			// The host adds its grant namespace; compare the actual caller-sent value.
			parts := strings.Split(identity.session, ":")
			identity.session = parts[len(parts)-1]
			if len(identity.session) != 64 || len(identity.conversation) != 64 {
				t.Fatal("host did not receive opaque identifiers")
			}
			if i == 0 {
				first = identity
			} else if identity != first {
				t.Fatal("conversation identity changed within grant")
			}
		}
		observed = append(observed, first)
	}
	if observed[0].session == observed[1].session || observed[0].conversation == observed[1].conversation {
		t.Fatal("host correlated independently redeemed grants")
	}
}
