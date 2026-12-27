package exit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// ServeRemote serves channel "bridge.turn": a turn, answered, or, asked
// again, answered from the answer kept.
func (h Server) ServeRemote(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	return h.serve(ctx, peer, payload, ch, false)
}

// ServeResume serves channel "bridge.resume": the answer to a turn whose
// requester's link dropped, from the event it asks on.
func (h Server) ServeResume(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel) error {
	return h.serve(ctx, peer, payload, ch, true)
}

func (h Server) serve(ctx context.Context, peer keywire.Peer, payload []byte, ch state.Channel, resume bool) (result error) {
	began := time.Now()
	// record is the turn's, until a run takes it, or it follows a kept
	// answer, which has its own.
	var record *turnRecord
	defer func() {
		if record != nil && !h.Database.finish(record, result) {
			slog.Error("Exit usage not recorded")
		}
		if result != nil && !errors.Is(result, errFollowed) {
			slog.Info("exit turn failed", append(exitCause(result).Attrs(), "took", time.Since(began).Round(time.Millisecond).String())...)
		}
	}()
	if h.Database != nil {
		record = h.record(peer)
	}
	if err := h.Grants.Peer(peer); err != nil {
		return err
	}
	open := &apppb.EngineOpen{}
	if err := proto.Unmarshal(payload, open); err != nil {
		return &state.Rejection{Code: "invalid", Message: "malformed bridge"}
	}
	if err := h.Grants.Open(peer, open); err != nil {
		return err
	}
	e, engine, err := h.Resolve(ctx, open.GetAgent(), open.GetProvider())
	if err != nil {
		return err
	}
	attest, err := h.announce(ctx, ch, open, e, engine)
	if err != nil {
		return err
	}
	b, err := bridge.ReadChunked(ctx, ch, 64<<20)
	if err != nil {
		return err
	}
	receivedAt := time.Now()
	key, err := AnswerKey(peer.Key, open, b)
	if err != nil {
		clear(b)
		return err
	}
	turn, err := decodeTurn(b, attest.Agent)
	if err != nil {
		return err
	}
	if open.Session == "" || turn.Conversation == "" {
		clear(turn.SealKey)
		turn.SealKey = nil
	}
	handedOff := false
	defer func() {
		if !handedOff {
			clear(turn.SealKey)
		}
	}()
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
			failure = bridge.GuestFailure(failure)
			b, err := proto.Marshal(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: failure}})
			if err != nil {
				return err
			}
			return bridge.WriteChunked(ctx, ch, b)
		}
	}
	answers := h.Answers
	if answers == nil {
		answers = &Answers{}
	}
	if open.RequireProtection != 0 && !proto.Equal(attest, h.attestation(e, engine)) {
		return protectionChanged
	}
	if peer.Role == keywire.RoleGuest {
		if peer.Guest == nil {
			return &state.Rejection{Code: "forbidden", Message: "missing grant"}
		}
		key = sha256.Sum256(append(key[:], peer.Guest.Share[:]...))
		slog.Info("exit request received", "request", hex.EncodeToString(key[:12]), "read_ms", time.Since(began).Milliseconds(), "resume", resume, "seal_key", len(turn.GetSealKey()) == 32)
	}
	from := int(open.GetResumeFrom())
	if !resume {
		from = 0
	}
	a, start, err := answers.join(key, from, resume, attest, open.RequireProtection)
	if err != nil {
		return err
	}
	if start {
		runCtx, finish, err := h.Grants.Begin(context.WithoutCancel(ctx), peer, open)
		if err != nil {
			answers.end(a, err, false)
			answers.leave(a, false, true)
			return err
		}
		handedOff = true
		go h.run(runCtx, finish, answers, a, peer, open, e, engine, turn, record, began, receivedAt)
	} else {
		slog.Info("exit answer followed again", "from", from, "resume", resume)
	}
	record = nil
	return h.follow(ctx, ch, answers, a, from, peer.Role == keywire.RoleGuest)
}

// errFollowed marks a turn's failure told by its run, not again by each
// requester following it.
var errFollowed = errors.New("exit: followed")

// run answers turn into a, on ctx, which the requester's link dropping
// does not end: its asking to stop, a grant's end or KeepAnswersFor do.
func (h Server) run(ctx context.Context, finish func(*apppb.BridgeUsage) bool, answers *Answers, a *answer, peer keywire.Peer,
	open *apppb.EngineOpen, e bridge.Engine, engine *bridge.Provider, turn *apppb.BridgeTurn, record *turnRecord, began, receivedAt time.Time) {
	defer clear(turn.SealKey)
	run, hosted := ctx.(runContext)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers.mu.Lock()
	a.cancel = cancel
	if a.gone {
		cancel()
	}
	answers.mu.Unlock()
	var usage *apppb.BridgeUsage
	whole := false
	caller := bridge.BridgeCaller{Node: peer.Node.String(), Session: open.GetSession(),
		Limits: h.Limits.BridgeLimits(open.GetAgent(), engine)}
	if peer.Role == keywire.RoleGuest {
		caller.GrantID = hex.EncodeToString(peer.Guest.Share[:])
		caller.Node = peer.Key.String()
		if caller.Session != "" {
			caller.Session = "exit:" + peer.Key.String() + ":" + caller.Session
		}
	}
	if open.RequireProtection != 0 {
		caller.Attest = a.attest
	}
	// A non-cooperative engine may report events or return after shutdown.
	// Freeze the last accepted usage and settle exactly once in either case.
	var mu sync.Mutex
	settled := false
	end := func(err error) {
		mu.Lock()
		if settled {
			mu.Unlock()
			return
		}
		settled = true
		mu.Unlock()
		if hosted && record != nil {
			// Count the database write before releasing the grant. A busy
			// SQLite writer must not also prevent saving grants.json.
			run.host.runs.Add(1)
		}
		grantSaved := finish(usage)
		historySaved := true
		if record != nil {
			historySaved = h.Database.finish(record, err)
			if hosted {
				run.host.runs.Done()
			}
		}
		told := err
		if err != nil && peer.Role == keywire.RoleGuest {
			told = &state.Rejection{Code: "failed", Message: "the Exit engine could not answer this turn"}
		}
		if told != nil {
			told = followedError{told}
		}
		answers.end(a, told, whole && err == nil)
		if !grantSaved {
			slog.Error("recording Exit grant usage failed")
		}
		if !historySaved {
			slog.Error("Exit usage not recorded")
		}
		if err != nil {
			slog.Info("exit turn failed", append(exitCause(err).Attrs(), "took", time.Since(began).Round(time.Millisecond).String())...)
		}
	}
	if hosted {
		defer context.AfterFunc(run.host.cutoff, func() { end(context.Canceled) })()
	}
	// Keep events in order across catalog and window I/O without making
	// shutdown wait for either.
	var events sync.Mutex
	err := e.Serve(ctx, caller, engine, turn, func(ev *apppb.BridgeEvent) error {
		events.Lock()
		windowSaved := true
		defer func() {
			events.Unlock()
			reportWindowSave(windowSaved)
		}()
		mu.Lock()
		if settled {
			mu.Unlock()
			return context.Canceled
		}
		if record != nil {
			record.event(ev)
		}
		if u := ev.GetUsage(); u != nil {
			usage = proto.CloneOf(u)
			if peer.Role == keywire.RoleGuest {
				usage.ProtoReflect().SetUnknown(nil)
			}
		}
		mu.Unlock()

		if n := reportedWindow(ev); n > 0 && h.Windows != nil && h.windowAllowed(ctx, open.GetAgent(), engine, turn.GetModel()) {
			// A window writer can be slow. Wait for it before taking the
			// settlement lock, and release that lock before persistence.
			w := h.Windows
			w.mu.Lock()
			mu.Lock()
			done := settled
			changed := !done && w.learnLocked(open.GetAgent(), open.GetProvider(), turn.GetModel(), n)
			mu.Unlock()
			windowSaved = !changed || w.save()
			w.mu.Unlock()
			if done {
				return context.Canceled
			}
		}
		terminal := ev.GetStop() != nil || ev.GetError() != nil || ev.GetNativeNeeded() != nil
		if peer.Role == keywire.RoleGuest {
			ev = guestEngineEvent(ev, h.HideEngineErrors != nil && h.HideEngineErrors())
			ev.ExitProcessingUs = 0
			if terminal {
				ev.ExitProcessingUs = time.Since(receivedAt).Microseconds()
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := proto.Marshal(ev)
		if err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		if settled {
			return context.Canceled
		}
		if err := answers.add(a, b, terminal); err != nil {
			return err
		}
		whole = ev.GetStop() != nil
		return nil
	})
	end(err)
}

// followedError is a run's failure as its requesters are told it: logged
// and recorded once, by the run.
type followedError struct{ error }

func (f followedError) Unwrap() []error { return []error{f.error, errFollowed} }

// GivenWait bounds the wait, once all of an answer is sent, for its
// requester to end its side, which tells it has it all.
const GivenWait = 10 * time.Second

// follow sends a's events from from on to ch until a ends, and ends with
// what a did. The requester sending a message asks it to stop; its link
// dropping, or its side ending before a does, leaves a running, kept.
func (h Server) follow(ctx context.Context, ch state.Channel, answers *Answers, a *answer, from int, guest bool) error {
	asked := make(chan error, 1)
	go func() { asked <- requesterLeft(ctx, ch) }()
	sent := from
	for {
		events, terminal, done, more, err := answers.next(a, sent)
		for _, b := range events {
			if werr := bridge.WriteChunked(ctx, ch, b); werr != nil {
				return h.left(answers, a, sent, <-asked)
			}
			if guest && sent == from {
				slog.Info("exit first event sent", "request", hex.EncodeToString(a.key[:12]), "from", from)
			}
			sent++
			if guest && sent == terminal {
				slog.Info("exit answer sent", "request", hex.EncodeToString(a.key[:12]), "events", sent)
			}
		}
		if done {
			given := err != nil
			if !given {
				select {
				case r := <-asked:
					given = r == nil || errors.Is(r, io.EOF)
				case <-time.After(GivenWait):
				}
			}
			if !given {
				slog.Info("exit answer kept", "reason", "not_confirmed", "events", sent)
			}
			answers.leave(a, false, given)
			return err
		}
		select {
		case <-more:
		case r := <-asked:
			return h.left(answers, a, sent, r)
		}
	}
}

// errChannelHeld is a channel whose handler was ended while the
// requester's side was still there: refused, past its deadline, or the
// Node closing.
var errChannelHeld = errors.New("exit: the channel was ended here")

// channelEndWithin bounds the wait, once a channel's handler is ended,
// for the channel to tell why: its link dropped, or it is held still.
const channelEndWithin = 2 * time.Second

// requesterLeft waits for the requester to send, which asks the answer to
// stop, or for its side to end: nil, the link's error, or errChannelHeld.
func requesterLeft(ctx context.Context, ch state.Channel) error {
	_, err := ch.Recv(ctx)
	if ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
		return err
	}
	// The handler ends as the connection does, maybe before the channel
	// tells it: a channel still held is ended here.
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), channelEndWithin)
	defer cancel()
	if _, err = ch.Recv(wait); wait.Err() != nil {
		return errChannelHeld
	}
	return err
}

// left stops following a, its requester having sent a message, or its
// side ended, as asked says: a message, or the channel ended here, stops
// a; the link dropping, or the requester's side ending, keeps it.
func (Server) left(answers *Answers, a *answer, sent int, asked error) error {
	if asked == nil || errors.Is(asked, errChannelHeld) {
		slog.Info("exit answer stopped", "events", sent)
		answers.leave(a, true, false)
		return nil
	}
	// The borrower closes its write side on the terminal event. That EOF
	// can beat engine accounting and answers.end, even on a healthy link.
	if errors.Is(asked, io.EOF) {
		answers.mu.Lock()
		delivered := a.terminal != 0 && sent >= a.terminal
		answers.mu.Unlock()
		if delivered {
			answers.leave(a, false, true)
			return nil
		}
	}
	slog.Info("exit answer kept", "reason", "link_lost", "events", sent)
	answers.leave(a, false, false)
	return nil
}

func guestEngineEvent(event *apppb.BridgeEvent, hide bool) *apppb.BridgeEvent {
	event = proto.CloneOf(event)
	event.ProtoReflect().SetUnknown(nil)
	if usage := event.GetUsage(); usage != nil {
		usage.ProtoReflect().SetUnknown(nil)
	}
	if failure := event.GetError(); failure != nil {
		auth := failure.Kind == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH
		failure = bridge.GuestFailure(failure)
		if auth && !hide {
			failure.Message = bridge.SignInFailure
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
	case errors.As(err, &rejection) && (rejection.Code == "forbidden" || rejection.Code == "refused" || rejection.Code == "invalid" || rejection.Code == "gone"):
		return bridge.Cause{Class: bridge.CauseRefused}
	}
	return bridge.Cause{Class: bridge.CauseEngineIO}
}
