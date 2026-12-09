package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"time"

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

// remoteBridge has the agent open names on node answer turn.
func (a *App) remoteBridge(ctx context.Context, node keywire.NodeID, open *apppb.EngineOpen,
	turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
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
	return exchangeBridge(ctx, c, open, turn, send, fail)
}

func exchangeBridge(ctx context.Context, c *state.Client, open *apppb.EngineOpen, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error, fail func(error) error) error {
	began := time.Now()
	events := 0
	// broke logs where the exchange with the answering Node broke, before
	// fail tells the agent: the link, not the engine, as the agent sees
	// either as "Server error mid-response".
	broke := func(stage string, err error) error {
		slog.Info("bridge link failed", linkAttrs(ctx, stage, events, time.Since(began), err)...)
		return fail(err)
	}
	head, err := proto.Marshal(open)
	if err != nil {
		return err
	}
	ch, err := c.OpenChannel(ctx, bridgeChannel, head)
	if err != nil {
		var failure *state.Failure
		if !errors.As(err, &failure) {
			slog.Info("bridge link failed", linkAttrs(ctx, "open", 0, time.Since(began), err)...)
			return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, "the Node answering this bridge cannot be reached: "+err.Error()))
		}
		return broke("open", err)
	}
	defer func() { _ = ch.Close() }()
	b, err := proto.Marshal(turn)
	if err != nil {
		return err
	}
	if err := bridge.WriteChunked(ctx, ch, b); err != nil {
		return broke("send", err)
	}
	for {
		b, err := bridge.ReadChunked(ctx, ch, maxBridgeEvent)
		if errors.Is(err, io.EOF) {
			return broke("read", errors.New("the answering Node ended the answer early"))
		}
		if err != nil {
			return broke("read", err)
		}
		e := &apppb.BridgeEvent{}
		if err := proto.Unmarshal(b, e); err != nil {
			return fail(err)
		}
		events++
		if err := send(e); err != nil {
			return err
		}
		if bridgeEnded(e) {
			return nil
		}
	}
}

// maxLinkError bounds the transport's words a log line carries.
const maxLinkError = 160

// linkAttrs say where and how an exchange broke: the stage, the events
// passed on before, how long it ran, and the transport's own words, as
// "mux: stream reset by remote side"; of a failure the answering Node
// sent, only its code, its message being the engine's.
func linkAttrs(ctx context.Context, stage string, events int, took time.Duration, err error) []any {
	attrs := []any{"stage", stage, "events", events, "took", took.Round(time.Millisecond).String()}
	var failure *state.Failure
	switch {
	case ctx.Err() != nil:
		attrs = append(attrs, "cause", bridge.CauseCancelled)
	case errors.As(err, &failure):
		attrs = append(attrs, "cause", "remote_failure", "code", failure.Code)
	default:
		attrs = append(attrs, "cause", bridge.CauseLinkLost, "error", bridge.Bound(err.Error(), maxLinkError))
	}
	return attrs
}

// networkNode tells whether peer is another Node of this Network, as the
// roster admits it now.
func (a *App) networkNode(peer keywire.Peer) bool {
	if peer.Role != keywire.RoleOwner || peer.Node == (keywire.NodeID{}) || a.Nodes == nil {
		return false
	}
	return slices.ContainsFunc(a.Nodes.Others(), func(n NodeInfo) bool { return n.ID == peer.Node })
}
