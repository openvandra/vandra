package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

// bridgeWatch follows a bridged request as its agent is answered, to say
// in the log why it failed: what the agent was told is all it shows, and
// that only as "Server error mid-response".
type bridgeWatch struct {
	began   time.Time
	failure *apppb.BridgeError
	stopped bool
	// shown says content reached the agent before the failure.
	shown bool
	// unsent is why an event first could not be passed on. It is kept from
	// where it happened: an engine in a plugin returns it as words alone.
	unsent error
}

// watching is send, with what passes through it followed.
func (w *bridgeWatch) watching(send func(*apppb.BridgeEvent) error) func(*apppb.BridgeEvent) error {
	return func(e *apppb.BridgeEvent) error {
		w.saw(e)
		err := send(e)
		if err != nil && w.unsent == nil {
			w.unsent = err
		}
		return err
	}
}

func (w *bridgeWatch) saw(e *apppb.BridgeEvent) {
	switch {
	case e.GetStop() != nil:
		w.stopped = true
	case e.GetError() != nil:
		// A refusal another route answers after is not the request's end.
		w.failure = e.GetError()
		w.stopped = false
	case e.GetText() != "" || e.GetCall() != nil || e.GetThinking() != nil:
		w.shown = true
	}
}

// log says why the request failed, if it did, one line of no content:
// its cause, as the failure's kind and words or the error say it.
func (w *bridgeWatch) log(ctx context.Context, bridgeID string, err error) {
	if w.stopped && err == nil {
		return
	}
	cause := bridge.Cause{Class: bridge.CauseNoStop}
	kind := ""
	switch {
	case w.unsent != nil:
		cause.Class = bridge.CauseRequesterGone
		if is := (*dialect.IssueError)(nil); errors.As(w.unsent, &is) {
			cause.Class = bridge.CauseUnwritable
		}
	case w.failure != nil:
		cause = bridge.FailureCause(w.failure)
		kind = strings.ToLower(strings.TrimPrefix(w.failure.GetKind().String(), "BRIDGE_ERROR_KIND_"))
	case errors.Is(err, context.DeadlineExceeded):
		cause.Class = bridge.CauseDeadline
	case errors.Is(err, context.Canceled) || ctx.Err() != nil:
		cause.Class = bridge.CauseCancelled
	case err != nil:
		cause = bridge.ParseCause(err.Error())
		if cause.Class == bridge.CauseUnknown {
			cause.Class = bridge.CauseEngineIO
		}
	}
	attrs := append([]any{"bridge", bridgeID}, cause.Attrs()...)
	if kind != "" {
		attrs = append(attrs, "kind", kind)
	}
	attrs = append(attrs, "shown", w.shown, "took", time.Since(w.began).Round(time.Millisecond).String())
	slog.Info("bridge request failed", attrs...)
}
