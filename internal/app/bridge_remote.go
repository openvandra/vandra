package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"time"

	keywire "github.com/Bowl42/keywire/go"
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
	redial := func(ctx context.Context) (*state.Client, func(), error) {
		c, err := a.Nodes.Client(ctx, node)
		return c, func() {}, err
	}
	return exchangeBridge(ctx, c, redial, open, turn, send, fail)
}

// exchangeBridge has c answer turn, passing its events to send. Should
// the link drop mid-answer, redial, unless nil, reaches the answering
// Node again, for resumeWithin, to go on with the answer from the event
// it broke at: the answering Node finishes it anyway. Stopping, as ctx
// ends or send fails, tells the answering Node to stop.
func exchangeBridge(ctx context.Context, c *state.Client, redial func(context.Context) (*state.Client, func(), error),
	open *apppb.EngineOpen, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error, fail func(error) error) error {
	began := time.Now()
	head, err := proto.Marshal(open)
	if err != nil {
		return err
	}
	b, err := proto.Marshal(turn)
	if err != nil {
		return err
	}
	ch, err := openAnswer(ctx, c, bridgeChannel, head)
	if err != nil {
		var failure *state.Failure
		if !errors.As(err, &failure) {
			slog.Info("bridge link failed", linkAttrs(ctx, "open", 0, time.Since(began), err)...)
			return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, "the Node answering this bridge cannot be reached: "+err.Error()))
		}
		slog.Info("bridge link failed", linkAttrs(ctx, "open", 0, time.Since(began), err)...)
		return fail(err)
	}
	return exchangeBridgeChannel(ctx, ch, redial, open, b, began, send, fail, nil)
}

func exchangeBridgeChannel(ctx context.Context, ch state.Channel, redial func(context.Context) (*state.Client, func(), error),
	open *apppb.EngineOpen, b []byte, began time.Time, send func(*apppb.BridgeEvent) error, fail func(error) error, sent func()) error {
	events := 0
	// broke logs where the exchange with the answering Node broke, before
	// fail tells the agent: the link, not the engine, as the agent sees
	// either as "Server error mid-response".
	broke := func(stage string, err error) error {
		slog.Info("bridge link failed", linkAttrs(ctx, stage, events, time.Since(began), err)...)
		return fail(err)
	}
	stop := true
	var closers []func()
	defer func() {
		if stop {
			stopAnswer(ch)
		}
		_ = ch.Close()
		for _, close := range closers {
			close()
		}
	}()
	if err := bridge.WriteChunked(ctx, ch, b); err != nil {
		stop = false
		return broke("send", err)
	}
	if sent != nil {
		sent()
	}
	lost, err := answerOn(ctx, ch, &events, send)
	if lost != nil && redial != nil && events > 0 && ctx.Err() == nil && !remoteFailure(lost) {
		slog.Info("bridge link failed", append(linkAttrs(ctx, "read", events, time.Since(began), lost), "resuming", true)...)
		until := time.Now().Add(resumeWithin)
		for lost != nil && ctx.Err() == nil && !remoteFailure(lost) {
			again, closeConn, rerr := reattach(ctx, redial, open, b, events, until)
			if rerr != nil {
				slog.Info("bridge answer not resumed", linkAttrs(ctx, "resume", events, time.Since(began), rerr)...)
				break
			}
			_ = ch.Close()
			ch = again
			if sent != nil {
				sent()
			}
			closers = append(closers, closeConn)
			slog.Info("bridge answer resumed", "events", events)
			lost, err = answerOn(ctx, ch, &events, send)
		}
	}
	switch {
	case err != nil:
		return err
	case lost != nil && ctx.Err() != nil:
		return broke("read", lost)
	case lost != nil:
		stop = false
		return broke("read", lost)
	}
	stop = false
	return nil
}

// resumeChannel goes on with an answer whose link dropped, from the event
// EngineOpen.resume_from on.
const resumeChannel = "bridge.resume"

// resumeWithin bounds how long an answer whose link dropped is resumed:
// within the five minutes an agent waits on an answer gone silent.
var resumeWithin = 4 * time.Minute

// answerOn passes the events ch brings to send until one ends the answer.
// lost is why ch broke before; err is send's or a malformed event's.
func answerOn(ctx context.Context, ch state.Channel, events *int, send func(*apppb.BridgeEvent) error) (lost, err error) {
	for {
		b, err := bridge.ReadChunked(ctx, ch, maxBridgeEvent)
		if errors.Is(err, io.EOF) {
			return errors.New("the answering Node ended the answer early"), nil
		}
		if err != nil {
			return err, nil
		}
		e := &apppb.BridgeEvent{}
		if err := proto.Unmarshal(b, e); err != nil {
			return nil, err
		}
		*events++
		if err := send(e); err != nil {
			return nil, err
		}
		if bridgeEnded(e) {
			return nil, nil
		}
	}
}

// reattach opens the answer to turn again, from event from on, through a
// client redial gives, trying until until.
func reattach(ctx context.Context, redial func(context.Context) (*state.Client, func(), error),
	open *apppb.EngineOpen, turn []byte, from int, until time.Time) (state.Channel, func(), error) {
	open = proto.CloneOf(open)
	open.ResumeFrom = uint32(from)
	head, err := proto.Marshal(open)
	if err != nil {
		return nil, nil, err
	}
	wait := exitRetryFirst
	for {
		c, closeConn, err := redial(ctx)
		if err == nil {
			var ch state.Channel
			if ch, err = openAnswer(ctx, c, resumeChannel, head); err == nil {
				if err = bridge.WriteChunked(ctx, ch, turn); err == nil {
					return ch, closeConn, nil
				}
				_ = ch.Close()
			}
			closeConn()
			// Kept no longer, not known to an older Node, or refused.
			if remoteFailure(err) {
				return nil, nil, err
			}
		}
		if time.Now().Add(wait).After(until) {
			return nil, nil, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, exitRetryMost)
	}
}

// remoteFailure tells whether err is the answering Node's own failure, not
// the link's, but for busy, which passes.
func remoteFailure(err error) bool {
	var f *state.Failure
	return errors.As(err, &f) && f.Code != "busy"
}

// openAnswer opens channel name on c, the open bound to ctx, the channel
// not: ctx ending would reset it, and the answering Node would take that
// for a link dropping rather than the stop stopAnswer tells.
func openAnswer(ctx context.Context, c *state.Client, name string, head []byte) (state.Channel, error) {
	open, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	ch, err := c.OpenChannel(open, name, head)
	if !stop() || err != nil {
		cancel()
		if err == nil {
			err = ctx.Err()
		}
		return nil, err
	}
	return ch, nil
}

// stopAnswerWithin bounds telling the answering Node to stop.
const stopAnswerWithin = 2 * time.Second

// stopAnswer asks the Node answering on ch to stop: an empty message, the
// only one sent after the turn.
func stopAnswer(ch state.Channel) {
	ctx, cancel := context.WithTimeout(context.Background(), stopAnswerWithin)
	defer cancel()
	_ = ch.Send(ctx, []byte{})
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
