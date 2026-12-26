package bridgeconv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// Group names the runs a turn may go on in: those of its caller (the
// Node, or a grant's key, asking), session and route, of the conversation
// its agent names, on its Thread. A run is never another caller's or
// session's. An agent's subagents and side requests share the
// conversation's name, but not its thread, so that none takes or ends
// another's run; within a group, a turn goes on in the run whose
// conversation it follows.
func Group(caller, session, route string, turn *apppb.BridgeTurn) string {
	return hash([]byte(caller + "\x00" + session + "\x00" + route + "\x00" + turn.GetConversation() + "\x00" + Thread(turn)))
}

// Refusal is a turn an engine turns away, told to the requester as kind.
type Refusal struct {
	Kind apppb.BridgeErrorKind
	Msg  string
	// Reason, Tokens and Window say more, as BridgeError does.
	Reason         apppb.BridgeErrorReason
	Tokens, Window int64
}

func (e *Refusal) Error() string { return e.Msg }

// Event is the refusal as the requester is told it.
func (e *Refusal) Event() *apppb.BridgeEvent {
	return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: e.Kind, Message: e.Msg, Reason: e.Reason, Tokens: e.Tokens, Window: e.Window}}}
}

// maxNamedModel bounds the requester's model name echoed in a refusal.
const maxNamedModel = 128

// Unlisted refuses a turn naming a model by, its engine's provider or
// sign-in, does not list: a model picked runs as named or not at all; only
// none picked takes a default.
func Unlisted(by, model string) *Refusal {
	if len(model) > maxNamedModel {
		model = model[:maxNamedModel]
	}
	return &Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, Reason: apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED, Msg: by + " does not list model " + model}
}

// Run is an engine's live answer to one bridged conversation.
type Run interface {
	Conv() *Conversation
	Alive() bool
	// Close ends it; it may be called more than once.
	Close()
}

// evictFirst may be implemented by a run whose idle process should yield its
// pool slot before multi-turn conversations (such as a one-shot side fork).
type evictFirst interface {
	EvictFirst() bool
}

// Runs keeps an engine's runs, at most Max of them: past that, the least
// recently used makes room. A run is not ended for being idle; one ended
// is the engine's to resume where it can.
type Runs[R Run] struct {
	Max  int
	Exit bool

	mu   sync.Mutex
	runs []*held[R]
	// gone are the runs ended last, to say why a conversation's is gone.
	gone     []goneRun
	closing  bool
	starting sync.WaitGroup
	// ending are runs being closed, by group, until they are: a run of the
	// group starts only once they have, so that it may resume one.
	ending map[string][]chan struct{}
}

type held[R Run] struct {
	idle    *time.Timer
	run     R
	id      string
	started bool
	// thread digests the conversation the run was at when last let go:
	// a turn whose own items pass through it is of its thread.
	thread  string
	group   string
	session string
	busy    bool
	// answering digests the request a busy run answers: the same again,
	// as a requester retrying one it gave up on, waits for it.
	answering string
	used      time.Time
	ready     chan struct{}
	cancel    context.CancelFunc
	// rebuilds counts runs started in a row for its thread while the one
	// before waited on calls: a turn its next request never continued.
	rebuilds int
}

// maxRebuilds bounds the runs an Exit starts anew within one turn, for a
// request that should have continued the run waiting on its calls.
const maxRebuilds = 3

// goneRun is a run ended, as its thread's next turn is told: no content.
type goneRun struct {
	group, thread, id, reason string
}

// maxGone bounds the runs ended that are remembered.
const maxGone = 64

// ended logs h's end for reason, with why where it says more, and
// remembers it; mu is held.
func (t *Runs[R]) ended(h *held[R], reason string, why ...any) {
	h.stopIdle()
	slog.Info("bridge run ended", append([]any{"reason", reason, "group", short(h.group), "run", h.id}, why...)...)
	if len(t.gone) == maxGone {
		t.gone = slices.Delete(t.gone, 0, 1)
	}
	t.gone = append(t.gone, goneRun{group: h.group, thread: h.thread, id: h.id, reason: reason})
}

// short is a few characters of a digest, to match log lines by.
func short(digest string) string { return digest[:min(len(digest), 8)] }

func newRunID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ErrClosed is a claim on Runs being closed.
var ErrClosed = errors.New("the engine is closing")

// Claim holds busy the run of group whose conversation turn goes on, if
// fits says it takes it as asked, else starts one with start. In is what
// the run is to be given.
func (t *Runs[R]) Claim(ctx context.Context, group, session string, turn *apppb.BridgeTurn, fits func(R) bool,
	start func(ctx context.Context) (R, Input, error)) (r R, in Input, err error) {
	t.mu.Lock()
	if t.closing {
		t.mu.Unlock()
		return r, in, ErrClosed
	}
	now := time.Now()
	answering := ownDigest(turn.GetItems())
	for _, h := range t.runs {
		if h.busy && h.group == group && h.answering == answering {
			t.mu.Unlock()
			return r, in, &Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, Msg: "the conversation is answering this request"}
		}
	}
	var drop []*held[R]
	t.runs = slices.DeleteFunc(t.runs, func(h *held[R]) bool {
		dead := h.started && !h.busy && !h.run.Alive()
		if dead {
			t.ended(h, "process_exited")
			drop = append(drop, h)
		}
		return dead
	})
	// Why no run goes on: that of the run of turn's own thread last let
	// go, as siblings in the group miss for reasons of their own.
	threads := threadDigests(turn.GetItems())
	var own *held[R]
	reason, siblings := "", 0
	miss := func(h *held[R], why string) {
		siblings++
		if threads[h.thread] && (own == nil || h.used.After(own.used)) {
			own, reason = h, why
		}
	}
	for i, h := range t.runs {
		if h.group != group {
			continue
		}
		if !h.started || h.busy {
			miss(h, "answering")
			continue
		}
		in, why := h.run.Conv().FollowReason(turn)
		if why != "" {
			miss(h, why)
			continue
		}
		if fits(h.run) {
			h.stopIdle()
			h.busy, h.used, h.answering, h.rebuilds = true, now, answering, 0
			t.mu.Unlock()
			t.end(drop, false)
			return h.run, in, nil
		}
		// Its conversation, asked otherwise now: a new run takes it on.
		own, reason = h, "settings_changed"
		t.ended(h, reason)
		t.runs = slices.Delete(t.runs, i, i+1)
		drop = append(drop, h)
		break
	}
	attrs := []any{"group", short(group), "siblings", siblings}
	rebuilds := 0
	if own != nil && own.started && !own.busy && len(own.run.Conv().Pending()) != 0 {
		rebuilds = own.rebuilds + 1
		if t.Exit && rebuilds > maxRebuilds {
			t.mu.Unlock()
			t.end(drop, false)
			slog.Info("bridge turn not continued", "group", short(group), "reason", reason, "rebuilds", rebuilds)
			return r, in, &Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, Msg: "the conversation could not be continued"}
		}
	}
	if rebuilds > 0 {
		attrs = append(attrs, "rebuilds", rebuilds)
	}
	if own != nil {
		attrs = append(attrs, "previous", own.id)
		if reason == "history_changed" && !own.busy {
			if i, kind := diverged(own.run.Conv().seen, turn.GetItems()); i >= 0 {
				attrs = append(attrs, "diverged_at", i, "diverged_kind", kind, "run_items", len(own.run.Conv().seen))
			}
		}
	} else {
		reason = "no_run"
		why := "new_conversation"
		if history, _ := split(turn.GetItems()); len(history) != 0 {
			why = "unknown"
		}
		for _, g := range slices.Backward(t.gone) {
			if g.group == group && threads[g.thread] {
				why = g.reason
				attrs = append(attrs, "previous", g.id)
				break
			}
		}
		attrs = append(attrs, "gone", why)
		// A sibling it did not follow at all: where the turn left the one
		// let go last, as an edit of what it was given shows.
		var last *held[R]
		for _, h := range t.runs {
			if h.group == group && h.started && !h.busy && (last == nil || h.used.After(last.used)) {
				last = h
			}
		}
		if last != nil {
			if i, kind := diverged(last.run.Conv().seen, turn.GetItems()); i >= 0 {
				attrs = append(attrs, "nearest", last.id, "diverged_at", i, "diverged_kind", kind, "run_items", len(last.run.Conv().seen))
			}
		}
	}
	if len(t.runs) >= t.Max {
		// Evict least recently used in four tiers so side forks and one-shot
		// utility calls never displace main conversations or live tool waits:
		// (0) idle one-shot side forks, (1) idle single-turn tool-less runs,
		// (2) idle main/multi-turn runs between turns, (3) runs waiting on
		// tool calls.
		oldest := -1
		rank := func(h *held[R]) int {
			if len(h.run.Conv().Pending()) != 0 {
				return 3
			}
			if ef, ok := any(h.run).(evictFirst); ok && ef.EvictFirst() {
				return 0
			}
			if h.run.Conv().OneShot() {
				return 1
			}
			return 2
		}
		for i, h := range t.runs {
			if !h.started || h.busy {
				continue
			}
			if oldest < 0 || rank(h) < rank(t.runs[oldest]) ||
				rank(h) == rank(t.runs[oldest]) && h.used.Before(t.runs[oldest].used) {
				oldest = i
			}
		}
		if oldest < 0 {
			t.mu.Unlock()
			t.end(drop, false)
			return r, in, &Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, Msg: "too many conversations are being answered"}
		}
		t.ended(t.runs[oldest], "capacity_eviction")
		drop = append(drop, t.runs[oldest])
		t.runs = slices.Delete(t.runs, oldest, oldest+1)
	}
	// Held while starting, so that it counts against Max.
	startCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	slot := &held[R]{id: newRunID(), group: group, session: session, busy: true, answering: answering, used: now, ready: make(chan struct{}), cancel: cancel, rebuilds: rebuilds}
	attrs = append([]any{"reason", reason, "run", slot.id}, attrs...)
	defer close(slot.ready)
	t.runs = append(t.runs, slot)
	t.starting.Add(1)
	ending := slices.Clone(t.ending[group])
	t.mu.Unlock()
	defer t.starting.Done()
	t.end(drop, true)
	for _, done := range ending {
		<-done
	}

	r, in, err = start(startCtx)
	t.mu.Lock()
	current := slices.Contains(t.runs, slot)
	if err != nil {
		t.remove(slot)
		t.mu.Unlock()
		return r, in, err
	}
	if !current || t.closing {
		t.remove(slot)
		t.mu.Unlock()
		r.Close()
		var zero R
		return zero, Input{}, ErrClosed
	}
	slot.run, slot.started, slot.thread = r, true, r.Conv().digest
	t.mu.Unlock()
	if o, ok := any(r).(interface{ Origin() string }); ok {
		attrs = append(attrs, "origin", o.Origin())
	}
	slog.Info("bridge run started", attrs...)
	return r, in, nil
}

func (t *Runs[R]) remove(h *held[R]) {
	t.runs = slices.DeleteFunc(t.runs, func(x *held[R]) bool { return x == h })
}

// end closes runs, waiting for them where wait says; until they are
// closed, runs of their groups wait to start.
func (t *Runs[R]) end(drop []*held[R], wait bool) {
	if len(drop) == 0 {
		return
	}
	t.mu.Lock()
	if t.ending == nil {
		t.ending = map[string][]chan struct{}{}
	}
	dones := make([]chan struct{}, len(drop))
	for i, h := range drop {
		dones[i] = make(chan struct{})
		t.ending[h.group] = append(t.ending[h.group], dones[i])
	}
	t.mu.Unlock()
	var wg sync.WaitGroup
	for i, h := range drop {
		wg.Go(func() {
			h.run.Close()
			t.mu.Lock()
			t.ending[h.group] = slices.DeleteFunc(t.ending[h.group], func(c chan struct{}) bool { return c == dones[i] })
			if len(t.ending[h.group]) == 0 {
				delete(t.ending, h.group)
			}
			t.mu.Unlock()
			close(dones[i])
		})
	}
	if wait {
		wg.Wait()
	}
}

// Release lets r go after a request; a request that did not end well ends
// it, logged with why it failed.
func (t *Runs[R]) Release(r R, ok bool, why ...any) {
	t.mu.Lock()
	for _, h := range t.runs {
		if h.started && any(h.run) == any(r) {
			// Its holder is done with its conversation.
			h.busy, h.used, h.answering, h.thread = false, time.Now(), "", r.Conv().digest
			t.startIdle(h)
			if !ok {
				t.ended(h, "request_failed", why...)
				t.remove(h)
			}
			break
		}
	}
	t.mu.Unlock()
	if !ok {
		r.Close()
	}
}

// ID is r's id in the log, "" for a run not held.
func (t *Runs[R]) ID(r R) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, h := range t.runs {
		if h.started && any(h.run) == any(r) {
			return h.id
		}
	}
	return ""
}

// Take ends, for reason, the run of group between requests that pick
// chooses, and waits for it: as one a new run goes on from where it was,
// which only one of them may be. pick runs with the runs held, and says
// the run's id. ok says one was.
func (t *Runs[R]) Take(group, reason string, pick func(r R, id string) bool) (ok bool) {
	t.mu.Lock()
	var drop []*held[R]
	for i, h := range t.runs {
		if h.group == group && h.started && !h.busy && pick(h.run, h.id) {
			t.ended(h, reason)
			drop = append(drop, h)
			t.runs = slices.Delete(t.runs, i, i+1)
			break
		}
	}
	t.mu.Unlock()
	t.end(drop, true)
	return len(drop) != 0
}

// Peek visits every started run of group (including busy ones) without ending
// any, stopping once visit returns true. visit runs with the runs held.
func (t *Runs[R]) Peek(group string, visit func(r R, id string, busy bool) bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, h := range t.runs {
		if h.group == group && h.started && visit(h.run, h.id, h.busy) {
			return true
		}
	}
	return false
}

// Retry lets r go after a request whose answer failed with r intact, its
// conversation marked Failed: the request's retry goes on in it. why is
// why it failed.
func (t *Runs[R]) Retry(r R, why ...any) {
	t.mu.Lock()
	for _, h := range t.runs {
		if h.started && any(h.run) == any(r) {
			h.busy, h.used, h.answering, h.thread = false, time.Now(), "", r.Conv().digest
			t.startIdle(h)
			slog.Info("bridge run kept", append([]any{"reason", "request_failed", "group", short(h.group), "run", h.id}, why...)...)
			break
		}
	}
	t.mu.Unlock()
}

// Drop ends the runs that match and are not answering, for reason, and
// waits for them: as one whose agent's session another run is to go on
// from, as its caller kept it since. busy says one that matched is
// answering.
func (t *Runs[R]) Drop(reason string, match func(R) bool) (busy bool) {
	t.mu.Lock()
	var drop []*held[R]
	t.runs = slices.DeleteFunc(t.runs, func(h *held[R]) bool {
		if !h.started || !match(h.run) {
			return false
		}
		if h.busy {
			busy = true
			return false
		}
		t.ended(h, reason)
		drop = append(drop, h)
		return true
	})
	t.mu.Unlock()
	t.end(drop, true)
	return busy
}

// CloseSession ends session's runs: where ended, all of them, busy ones
// too, as its requests are over; else, a turn of it having stopped, those
// answering and those waiting on calls, whose results will not come. Runs
// between turns go on.
func (t *Runs[R]) CloseSession(session string, ended bool) {
	t.mu.Lock()
	var drop []*held[R]
	var starting []<-chan struct{}
	t.runs = slices.DeleteFunc(t.runs, func(h *held[R]) bool {
		if h.session != session || !ended && h.started && !h.busy && len(h.run.Conv().Pending()) == 0 {
			return false
		}
		if h.started {
			reason := "session_ended"
			if !ended {
				reason = "session_interrupted"
			}
			t.ended(h, reason)
			drop = append(drop, h)
		} else {
			h.cancel()
			starting = append(starting, h.ready)
		}
		return true
	})
	t.mu.Unlock()
	t.end(drop, true)
	for _, ready := range starting {
		<-ready
	}
}

// CloseAll ends every run and waits for them, and for runs starting, as
// the engine closes; Claim works again once it returns.
func (t *Runs[R]) CloseAll() {
	t.mu.Lock()
	t.closing = true
	var drop []*held[R]
	for _, h := range t.runs {
		if h.started {
			drop = append(drop, h)
		}
	}
	for _, h := range t.runs {
		h.stopIdle()
	}
	t.runs, t.gone = nil, nil
	t.mu.Unlock()
	t.end(drop, true)
	t.starting.Wait()
	t.mu.Lock()
	t.closing = false
	t.mu.Unlock()
}
