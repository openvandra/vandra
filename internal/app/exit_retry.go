package app

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	lending "github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

const (
	exitRetryFirst = time.Second
	exitRetryMost  = 10 * time.Second
)

// exitRetryLimit bounds how long a run through an Exit that cannot be
// reached, or that ends before answering, is tried again: as long as a
// lender's restart takes.
var exitRetryLimit = 2 * time.Minute

// answerThroughExit has Exit exit answer turn. Until any of its answer has
// reached the agent, an Exit that cannot be reached, is busy or ends the
// answer is tried again, for exitRetryLimit at most, so that a lender's
// short outage only slows the answer; once any has, a failure ends it.
func (a *App) answerThroughExit(ctx context.Context, exit string, open *apppb.EngineOpen, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	until := time.Now().Add(exitRetryLimit)
	wait := exitRetryFirst
	for first := true; ; first = false {
		again, err := a.tryExit(ctx, exit, open, turn, send, first, time.Now().Add(wait).Before(until))
		if !again {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, exitRetryMost)
	}
}

// tryExit makes one attempt; again says it failed before answering in a
// way worth trying again, which may allows. An Exit that cannot be
// reached on a request's first attempt is offline: told at once, as
// overloaded, which the agent tries again in its own time, rather than
// waited on for a restart it shows no sign of.
func (a *App) tryExit(ctx context.Context, exit string, open *apppb.EngineOpen, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error, first, may bool) (again bool, _ error) {
	retry := func() bool { return may && ctx.Err() == nil }
	head, err := proto.Marshal(open)
	if err != nil {
		return false, err
	}
	if err := a.sealTurn(exit, open, turn); err != nil {
		return false, err
	}
	defer func() { clear(turn.SealKey); turn.SealKey = nil }()
	body, err := proto.Marshal(turn)
	defer clear(body)
	if err != nil {
		return false, err
	}
	var request string
	var last *exitLease
	var firstEvent bool
	var usage *apppb.BridgeUsage
	defer func() { a.recordExitUsage(exit, usage) }()
	sent := false
	counted := func(event *apppb.BridgeEvent) error {
		// Busy before any answer is the Exit not taking runs now.
		if !sent && event.GetError().GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY && retry() {
			again = true
			return nil
		}
		sent = true
		if event.GetUsage() != nil {
			usage = proto.CloneOf(event.GetUsage())
		}
		return send(event)
	}
	onFail := func(err error) error {
		if err == unprotectedExit {
			return counted(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, unprotectedExit.Message))
		}
		var failure *state.Failure
		refused := errors.As(err, &failure) && (failure.Code == "forbidden" || failure.Code == "refused")
		if last != nil && (failure == nil && ctx.Err() == nil || failure != nil && failure.Code == "forbidden") {
			last.evict()
		}
		// A refusal or a malformed turn would be the same again.
		final := refused || failure != nil && failure.Code == "invalid"
		if !sent && !final && retry() {
			again = true
			return nil
		}
		if !sent && !final && failure == nil {
			// Still gone once the wait is over: offline, as busy, which
			// agents try again, rather than a failure they give up on.
			return counted(exitOffline())
		}
		kind, msg := apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, "the Exit engine could not answer this turn"
		if failure == nil {
			msg = "the connection to the Exit was lost mid-answer"
		}
		if !sent && !final {
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY
		}
		if refused {
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED
		}
		return counted(bridgeEvent(kind, msg))
	}
	began := time.Now()
	var lease *exitLease
	var ch state.Channel
	for attempt := range 2 {
		lease, err = a.acquireExit(ctx, exit)
		if err != nil {
			var rejection *state.Rejection
			turnedAway := errors.As(err, &rejection) && rejection.Code != "busy"
			if errors.Is(err, keywire.ErrShareEnded) || errors.Is(err, keywire.ErrRefused) || turnedAway {
				return false, send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, "the Exit refused this request"))
			}
			// Busy is an Exit restarting, which says so: waited on.
			if (!first || rejection != nil) && retry() {
				return true, nil
			}
			if rejection != nil {
				return false, send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, "the Exit is busy"))
			}
			return false, send(exitOffline())
		}
		key, keyErr := lending.AnswerKey(lease.public, open, body)
		if keyErr != nil {
			lease.release()
			return false, keyErr
		}
		request = hex.EncodeToString(key[:12])
		slog.Info("exit request opening", "request", request, "exit", exit, "via", exitRoute(lease.via), "reused", lease.reused, "acquire_ms", time.Since(began).Milliseconds())
		ch, err = openAnswer(ctx, lease.client, bridgeChannel, head)
		if err == nil {
			break
		}
		var failure *state.Failure
		transportErr := !errors.As(err, &failure) && ctx.Err() == nil
		if transportErr || failure != nil && failure.Code == "forbidden" {
			lease.evict()
		}
		reused := lease.reused
		lease.release()
		if attempt == 0 && reused && transportErr {
			// A pooled connection went stale before the channel opened; redial once.
			continue
		}
		slog.Info("bridge link failed", linkAttrs(ctx, "open", 0, time.Since(began), err)...)
		err = onFail(err)
		return again && err == nil, err
	}
	defer lease.release()
	last = lease
	redial := func(ctx context.Context) (*state.Client, func(), error) {
		last.evict()
		// Give back the dropped link's call slot first: with the others
		// taken, it is the one the resumed answer needs. Releasing is
		// idempotent, so the deferred release and closers stay as they are.
		last.release()
		next, err := a.acquireExit(ctx, exit)
		if err != nil {
			return nil, nil, err
		}
		last = next
		return next.client, next.release, nil
	}
	var sentAt time.Time
	var downstream time.Duration
	sentTurn := func() {
		sentAt = time.Now()
		firstEvent = true
		slog.Info("exit request sent", "request", request, "via", exitRoute(last.via), "elapsed_ms", time.Since(began).Milliseconds())
	}
	received := func(ev *apppb.BridgeEvent) error {
		// Older lenders may send arbitrary error text.
		if f := ev.GetError(); f != nil {
			clean := bridge.GuestFailure(f)
			if f.Kind == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED && f.Message == bridge.SignInFailure {
				clean.Message = f.Message
			}
			ev = &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: clean}, ExitProcessingUs: ev.ExitProcessingUs}
		}
		if firstEvent {
			firstEvent = false
			slog.Info("exit first event received", "request", request, "via", exitRoute(last.via), "elapsed_ms", time.Since(began).Milliseconds())
		}
		processing := ev.ExitProcessingUs
		ev.ExitProcessingUs = 0
		if bridgeEnded(ev) {
			// A resumed answer includes work on the previous link.
			transit := time.Duration(0)
			if last == lease {
				transit = lease.recordTransit(time.Since(sentAt)-downstream, processing)
			}
			slog.Info("exit answer received", "request", request, "via", exitRoute(last.via), "elapsed_ms", time.Since(began).Milliseconds(), "transit_ms", transit.Milliseconds())
		}
		before := time.Now()
		err := counted(ev)
		downstream += time.Since(before)
		return err
	}
	err = exchangeBridgeChannel(ctx, ch, redial, open, body, began, received, onFail, sentTurn)
	return again && err == nil, err
}

// exitOffline tells the agent its Exit's Node cannot be reached, as an
// overload, before any of the answer: its agent tries again.
func exitOffline() *apppb.BridgeEvent {
	return bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY,
		bridge.ExitOffline)
}
