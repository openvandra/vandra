package app

import (
	"context"
	"errors"
	"io"
	"slices"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// bridgeChannel carries a bridged turn to the Node whose agent answers it:
// a EngineOpen opens it, the turn follows, then the answer's events.
const bridgeChannel = "bridge.turn"

// maxBridgeEvent bounds one event of an answer, a tool call's arguments
// being the largest.
const maxBridgeEvent = 8 << 20

// remoteBridge has the agent open names on node answer turn, giving it
// seed's record if it asks.
func (a *App) remoteBridge(ctx context.Context, node keywire.NodeID, open *apppb.EngineOpen,
	seed func(context.Context) (*apppb.BridgeSeed, error), turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	fail := func(err error) error {
		var f *state.Failure
		if errors.As(err, &f) && (f.Code == "forbidden" || f.Code == "refused") {
			return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, f.Message))
		}
		return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, err.Error()))
	}
	c, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, "the Node answering this bridge cannot be reached: "+err.Error()))
	}
	return exchangeBridge(ctx, c, open, seed, turn, send, fail)
}

func exchangeBridge(ctx context.Context, c *state.Client, open *apppb.EngineOpen, seed func(context.Context) (*apppb.BridgeSeed, error), turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error, fail func(error) error) error {
	head, err := proto.Marshal(open)
	if err != nil {
		return err
	}
	ch, err := c.OpenChannel(ctx, bridgeChannel, head)
	if err != nil {
		var failure *state.Failure
		if !errors.As(err, &failure) {
			return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, "the Node answering this bridge cannot be reached: "+err.Error()))
		}
		return fail(err)
	}
	defer func() { _ = ch.Close() }()
	b, err := proto.Marshal(turn)
	if err != nil {
		return err
	}
	if err := bridge.WriteChunked(ctx, ch, b); err != nil {
		return fail(err)
	}
	for {
		b, err := bridge.ReadChunked(ctx, ch, maxBridgeEvent)
		if errors.Is(err, io.EOF) {
			return fail(errors.New("the answering Node ended the answer early"))
		}
		if err != nil {
			return fail(err)
		}
		e := &apppb.BridgeEvent{}
		if err := proto.Unmarshal(b, e); err != nil {
			return fail(err)
		}
		if e.GetSeed() {
			if err := sendSeed(ctx, ch, seed); err != nil {
				return fail(err)
			}
			continue
		}
		if err := send(e); err != nil {
			return err
		}
		if bridgeEnded(e) {
			return nil
		}
	}
}

// networkNode tells whether peer is another Node of this Network, as the
// roster admits it now.
func (a *App) networkNode(peer keywire.Peer) bool {
	if peer.Role != keywire.RoleOwner || peer.Node == (keywire.NodeID{}) || a.Nodes == nil {
		return false
	}
	return slices.ContainsFunc(a.Nodes.Others(), func(n NodeInfo) bool { return n.ID == peer.Node })
}
