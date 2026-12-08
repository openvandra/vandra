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

// recordTail bounds reading, once an answer has ended, the record its
// engine gives of it: as long as the longest record takes over a slow
// link.
const recordTail = 5 * time.Minute

// callerAnswers are what a caller answers an engine's asks with: its
// agent's own record, and the records it keeps of the engine's; either
// nil for none.
type callerAnswers struct {
	seed    func(context.Context) (*apppb.BridgeSeed, error)
	records bridge.RecordStore
}

// remoteBridge has the agent open names on node answer turn, answering
// what it asks with answers.
func (a *App) remoteBridge(ctx context.Context, node keywire.NodeID, open *apppb.EngineOpen,
	answers callerAnswers, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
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
	return exchangeBridge(ctx, c, nil, open, answers, turn, send, fail)
}

// exchangeBridge has c's Node answer turn; release, if set, is called once
// done with c, which may be after it returns.
func exchangeBridge(ctx context.Context, c *state.Client, release func(), open *apppb.EngineOpen, answers callerAnswers, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error, fail func(error) error) error {
	// The channel ends with ctx, unless handed on to read the record of
	// an answer that ended, which goes on past the request.
	chCtx, endCh := context.WithCancel(context.WithoutCancel(ctx))
	unlink := context.AfterFunc(ctx, endCh)
	handed := false
	defer func() {
		if !handed {
			unlink()
			endCh()
			if release != nil {
				release()
			}
		}
	}()
	head, err := proto.Marshal(open)
	if err != nil {
		return err
	}
	ch, err := c.OpenChannel(chCtx, bridgeChannel, head)
	if err != nil {
		var failure *state.Failure
		if !errors.As(err, &failure) {
			return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, "the Node answering this bridge cannot be reached: "+err.Error()))
		}
		return fail(err)
	}
	defer func() {
		if !handed {
			_ = ch.Close()
		}
	}()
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
			if err := sendSeed(ctx, ch, answers.seed); err != nil {
				return fail(err)
			}
			continue
		}
		if rec := e.GetRecord(); rec != nil {
			// Kept where it can be: an engine whose record is not kept
			// starts its next run anew.
			if answers.records != nil {
				if err := answers.records.Keep(ctx, rec); err != nil {
					slog.Warn("bridge record not kept", "err", err)
				}
			}
			continue
		}
		if r := e.GetRecall(); r != nil {
			if err := sendRecords(ctx, ch, answers.records, r); err != nil {
				return fail(err)
			}
			continue
		}
		if err := send(e); err != nil {
			return err
		}
		if e.GetStop() != nil && answers.records != nil {
			// The record of the answer comes after its stop: the agent
			// has the answer whole meanwhile, however long it takes.
			handed = true
			unlink()
			go keepAfter(ch, answers.records, func() {
				endCh()
				if release != nil {
					release()
				}
			})
			return nil
		}
		if bridgeEnded(e) {
			return nil
		}
	}
}

// keepAfter keeps what the engine gives on ch of the record of an answer
// that ended, until it ends ch, then ends ch and its client with done.
func keepAfter(ch state.Channel, records bridge.RecordStore, done func()) {
	defer done()
	defer func() { _ = ch.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), recordTail)
	defer cancel()
	for {
		b, err := bridge.ReadChunked(ctx, ch, maxBridgeEvent)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Warn("bridge record not kept", "err", err)
			}
			return
		}
		e := &apppb.BridgeEvent{}
		if proto.Unmarshal(b, e) != nil || e.GetRecord() == nil {
			return
		}
		if err := records.Keep(ctx, e.GetRecord()); err != nil {
			slog.Warn("bridge record not kept", "err", err)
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

// sendRecords answers an engine's recall on ch with what records keeps.
func sendRecords(ctx context.Context, ch state.Channel, records bridge.RecordStore, r *apppb.BridgeRecall) error {
	got := &apppb.BridgeRecords{}
	if records != nil {
		var err error
		if got, err = records.Recall(ctx, r); err != nil {
			// What cannot be read is as none kept: the engine starts anew.
			slog.Warn("bridge records not read", "err", err)
			got = &apppb.BridgeRecords{}
		}
	}
	b, err := proto.Marshal(got)
	if err != nil {
		return err
	}
	return bridge.WriteChunked(ctx, ch, b)
}
