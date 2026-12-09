package exit

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

func (h Server) ServeRemote(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) (result error) {
	began := time.Now()
	// served is the engine's own error, before a guest's is worded anew.
	var served error
	defer func() {
		if result != nil {
			why := result
			if served != nil {
				why = served
			}
			slog.Info("exit turn failed", append(exitCause(why).Attrs(), "took", time.Since(began).Round(time.Millisecond).String())...)
		}
	}()
	var record *turnRecord
	if h.Database != nil {
		record = h.record(peer)
		defer func() { h.Database.finish(record, result) }()
	}
	if err := h.Grants.Peer(peer); err != nil {
		return err
	}
	open := &apppb.EngineOpen{}
	if err := proto.Unmarshal(payload, open); err != nil {
		return &state.Rejection{Code: "invalid", Message: "malformed bridge"}
	}
	if record != nil {
		record.agent, record.provider = open.GetAgent(), open.GetProvider()
	}
	if err := h.Grants.Open(peer, open); err != nil {
		return err
	}
	ctx, finish, err := h.Grants.Begin(ctx, peer, open)
	if err != nil {
		return err
	}
	var usage *apppb.BridgeUsage
	defer func() { finish(usage) }()
	e, engine, err := h.Resolve(ctx, open.GetAgent(), open.GetProvider())
	if err != nil {
		return err
	}
	if record != nil && engine != nil {
		record.providerKind = engine.Kind
	}
	b, err := bridge.ReadChunked(ctx, ch, 64<<20)
	if err != nil {
		return err
	}
	turn := &apppb.BridgeTurn{}
	if err := proto.Unmarshal(b, turn); err != nil {
		return &state.Rejection{Code: "invalid", Message: "malformed turn"}
	}
	if record != nil {
		record.model = turn.GetModel()
	}
	// A grantee may name only an advertised model. An unknown or empty
	// catalog grants no model authority, including for endpoint providers.
	if peer.Role == keywire.RoleGuest && turn.Model != "" {
		if err := h.offers(ctx, open.GetAgent(), engine, turn.Model); err != nil {
			var unoffered modelNotOffered
			if !errors.As(err, &unoffered) {
				return err
			}
			failure := &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED,
				Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED, Message: unoffered.Message}
			if record != nil {
				record.event(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: failure}})
			}
			if h.hides() {
				failure = bridge.GuestFailure(failure)
			}
			b, err := proto.Marshal(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: failure}})
			if err != nil {
				return err
			}
			return bridge.WriteChunked(ctx, ch, b)
		}
	}
	caller := bridge.BridgeCaller{Node: peer.Node.String(), Session: open.GetSession(),
		Limits: h.Limits.BridgeLimits(open.GetAgent(), engine)}
	if peer.Role == keywire.RoleGuest {
		caller.Node = peer.Key.String()
		if caller.Session != "" {
			caller.Session = "exit:" + peer.Key.String() + ":" + caller.Session
		}
	}
	err = e.Serve(ctx, caller, engine, turn, func(ev *apppb.BridgeEvent) error {
		if record != nil {
			record.event(ev)
		}
		if n := reportedWindow(ev); n > 0 {
			h.Windows.Learn(open.GetAgent(), open.GetProvider(), turn.GetModel(), n)
		}
		if peer.Role == keywire.RoleGuest {
			ev = guestEngineEvent(ev, h.hides())
		}
		if ev.GetUsage() != nil {
			usage = proto.CloneOf(ev.GetUsage())
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := proto.Marshal(ev)
		if err != nil {
			return err
		}
		return bridge.WriteChunked(ctx, ch, b)
	})
	served = err
	if record != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		record.outcome = "cancelled"
	}
	if err != nil && peer.Role == keywire.RoleGuest {
		message := "the Exit engine could not answer this turn"
		if !h.hides() {
			message = bridge.Bound(err.Error(), bridge.MaxFailureMessage)
		}
		return &state.Rejection{Code: "failed", Message: message}
	}
	return err
}

// guestEngineEvent is event as a grantee sees it: only its declared
// fields, and a failure as bridge.LentFailure passes it on or, when the
// lender hides its engine's words, as bridge.GuestFailure words it.
func guestEngineEvent(event *apppb.BridgeEvent, hide bool) *apppb.BridgeEvent {
	event = proto.CloneOf(event)
	event.ProtoReflect().SetUnknown(nil)
	if usage := event.GetUsage(); usage != nil {
		usage.ProtoReflect().SetUnknown(nil)
	}
	if failure := event.GetError(); failure != nil {
		if hide {
			failure = bridge.GuestFailure(failure)
		} else {
			failure = bridge.LentFailure(failure)
		}
		event.Kind = &apppb.BridgeEvent_Error{Error: failure}
	}
	return event
}

// reportedWindow is the model's window event reports, or zero: its usage
// says it, and so does a prompt too long, which corrects at once a window
// that shrank.
func reportedWindow(event *apppb.BridgeEvent) int64 {
	if f := event.GetError(); f.GetReason() == apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH {
		if f.GetWindow() > 0 {
			return f.GetWindow()
		}
		_, window, _ := bridge.ParseTooLong(f.GetMessage())
		return window
	}
	return event.GetUsage().GetContextWindow()
}

// exitCause is why the Exit failed a turn, its engine's failures aside,
// which it passes on as events: a grant's limits or deadline, the
// requester gone, or the engine's error.
func exitCause(err error) bridge.Cause {
	var rejection *state.Rejection
	switch {
	// By the error alone: the turn's context is cancelled as it ends.
	case errors.Is(err, context.DeadlineExceeded):
		return bridge.Cause{Class: bridge.CauseDeadline}
	case errors.Is(err, context.Canceled):
		return bridge.Cause{Class: bridge.CauseCancelled}
	case errors.Is(err, keywire.ErrBusy):
		return bridge.Cause{Class: bridge.CauseBusy}
	case errors.As(err, &rejection) && rejection.Code == "busy":
		return bridge.Cause{Class: bridge.CauseBusy}
	case errors.As(err, &rejection) && (rejection.Code == "forbidden" || rejection.Code == "refused" || rejection.Code == "invalid"):
		return bridge.Cause{Class: bridge.CauseRefused}
	}
	return bridge.Cause{Class: bridge.CauseEngineIO}
}
