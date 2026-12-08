package app

import (
	"context"
	"errors"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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
func (a *App) answerThroughExit(ctx context.Context, exit string, open *apppb.EngineOpen, answers callerAnswers, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	until := time.Now().Add(exitRetryLimit)
	wait := exitRetryFirst
	for {
		again, err := a.tryExit(ctx, exit, open, answers, turn, send, time.Now().Add(wait).Before(until))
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
// way worth trying again, which may allows.
func (a *App) tryExit(ctx context.Context, exit string, open *apppb.EngineOpen, answers callerAnswers, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error, may bool) (again bool, _ error) {
	retry := func() bool { return may && ctx.Err() == nil }
	// The connection ends with ctx while the answer comes; one handed on
	// to read the record of an answer that ended outlives it.
	connCtx, endConn := context.WithCancel(context.WithoutCancel(ctx))
	defer context.AfterFunc(ctx, endConn)()
	cl, closeConn, err := a.exitClient(connCtx, exit)
	if err != nil {
		endConn()
		var rejection *state.Rejection
		turnedAway := errors.As(err, &rejection) && rejection.Code != "busy"
		if errors.Is(err, keywire.ErrShareEnded) || errors.Is(err, keywire.ErrRefused) || turnedAway {
			return false, send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, err.Error()))
		}
		if retry() {
			return true, nil
		}
		return false, send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, err.Error()))
	}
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
	err = exchangeBridge(ctx, cl, func() { closeConn(); endConn() }, open, answers, turn, counted, func(err error) error {
		var failure *state.Failure
		refused := errors.As(err, &failure) && (failure.Code == "forbidden" || failure.Code == "refused")
		// A refusal or a malformed turn would be the same again.
		final := refused || failure != nil && failure.Code == "invalid"
		if !sent && !final && retry() {
			again = true
			return nil
		}
		kind, msg := apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, err.Error()
		if !sent && !final {
			// Still gone once the wait is over: busy, which agents try
			// again, rather than a failure they give up on.
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY
		}
		if failure != nil {
			// The Exit's own words, which the agent shows as they are.
			msg = "Exit: " + failure.Message
		}
		if refused {
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED
		}
		return counted(bridgeEvent(kind, msg))
	})
	return again && err == nil, err
}
