package app

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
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
	if err := writeChunked(ctx, ch, b); err != nil {
		return fail(err)
	}
	for {
		b, err := readChunked(ctx, ch, maxBridgeEvent)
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

// serveRemoteBridge answers a turn another Node of the Network bridges to
// one of this Node's agents that answers bridges: with its own sign-in or
// with the provider asked.
func (a *App) serveRemoteBridge(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	if !a.networkNode(peer) {
		return &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes bridge turns"}
	}
	open := &apppb.EngineOpen{}
	if err := proto.Unmarshal(payload, open); err != nil || !validAgentID(open.GetAgent()) ||
		open.GetProvider() != "" && !validID(open.GetProvider()) ||
		open.GetSession() != "" && !a.sessionOf(peer.Node, open.GetSession()) {
		return invalid("malformed bridge")
	}
	e, engine, err := a.engine(ctx, open.GetAgent(), open.GetProvider())
	if err != nil {
		return err
	}
	b, err := readChunked(ctx, ch, maxBridgeBody)
	if err != nil {
		return err
	}
	turn := &apppb.BridgeTurn{}
	if err := proto.Unmarshal(b, turn); err != nil {
		return invalid("malformed turn")
	}
	caller := BridgeCaller{Node: peer.Node.String(), Session: open.GetSession(),
		Limits: a.bridgeLimits(open.GetAgent(), engine)}
	if caller.Session != "" {
		caller.Seed = func(ctx context.Context) (*apppb.BridgeSeed, error) {
			b, err := proto.Marshal(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Seed{Seed: true}})
			if err != nil {
				return nil, err
			}
			if err := writeChunked(ctx, ch, b); err != nil {
				return nil, err
			}
			if b, err = readChunked(ctx, ch, MaxBridgeSeed+4096); err != nil {
				return nil, err
			}
			seed := &apppb.BridgeSeed{}
			return seed, proto.Unmarshal(b, seed)
		}
	}
	return e.Serve(ctx, caller, engine, turn, func(ev *apppb.BridgeEvent) error {
		b, err := proto.Marshal(ev)
		if err != nil {
			return err
		}
		return writeChunked(ctx, ch, b)
	})
}

// writeChunked sends b as one message of a stream of them: its length,
// then itself in pieces a channel takes.
func writeChunked(ctx context.Context, ch state.Channel, b []byte) error {
	head := binary.AppendUvarint(nil, uint64(len(b)))
	first := min(len(b), state.DefaultLimits().MaxChannelMessage-len(head))
	if err := ch.Send(ctx, append(head, b[:first]...)); err != nil {
		return err
	}
	for b = b[first:]; len(b) > 0; {
		n := min(len(b), state.DefaultLimits().MaxChannelMessage)
		if err := ch.Send(ctx, b[:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// readChunked reads one message writeChunked sent, of at most limit bytes.
func readChunked(ctx context.Context, ch state.Channel, limit int) ([]byte, error) {
	first, err := ch.Recv(ctx)
	if err != nil {
		return nil, err
	}
	n, k := binary.Uvarint(first)
	if k <= 0 || n > uint64(limit) {
		return nil, fmt.Errorf("bridges: a message over %d bytes", limit)
	}
	b := make([]byte, 0, n)
	b = append(b, first[k:]...)
	for uint64(len(b)) < n {
		part, err := ch.Recv(ctx)
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, err
		}
		b = append(b, part...)
	}
	if uint64(len(b)) != n {
		return nil, errors.New("bridges: a message longer than it said")
	}
	return b, nil
}

// networkNode tells whether peer is another Node of this Network, as the
// roster admits it now.
func (a *App) networkNode(peer keywire.Peer) bool {
	if peer.Role != keywire.RoleOwner || peer.Node == (keywire.NodeID{}) || a.Nodes == nil {
		return false
	}
	return slices.ContainsFunc(a.Nodes.Others(), func(n NodeInfo) bool { return n.ID == peer.Node })
}
