package bridgeconv

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// RunKey names the run a turn goes on in: session's conversation, told
// apart within the session by the id its agent sends and by its opening,
// as an agent's subagents and side requests share its id. Model, effort,
// system and tools are not in it: a run goes on with them changed.
func RunKey(session, route string, turn *apppb.BridgeTurn) string {
	var opening []byte
	if len(turn.GetItems()) != 0 {
		opening, _ = proto.MarshalOptions{Deterministic: true}.Marshal(turn.GetItems()[0])
	}
	return hash([]byte(session + "\x00" + route + "\x00" + turn.GetConversation() + "\x00" + hash(opening)))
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

// Runs keeps an engine's runs by RunKey, at most Max of them, each ended
// once Idle unused or once its session is released.
type Runs[R Run] struct {
	Max  int
	Idle time.Duration

	mu       sync.Mutex
	runs     map[string]*held[R]
	closing  bool
	starting sync.WaitGroup
}

type held[R Run] struct {
	run     R
	started bool
	session string
	busy    bool
	used    time.Time
	ready   chan struct{}
	cancel  context.CancelFunc
}

// ErrClosed is a claim on Runs being closed.
var ErrClosed = errors.New("the engine is closing")

// Claim holds busy the run of key that can go on with turn, if fits says
// the live one takes it as asked, else starts one with start. In is what
// the run is to be given.
func (t *Runs[R]) Claim(ctx context.Context, key, session string, turn *apppb.BridgeTurn, fits func(R) bool,
	start func(ctx context.Context) (R, Input, error)) (r R, in Input, err error) {
	t.mu.Lock()
	if t.closing {
		t.mu.Unlock()
		return r, in, ErrClosed
	}
	if t.runs == nil {
		t.runs = map[string]*held[R]{}
	}
	now := time.Now()
	var drop []R
	for k, h := range t.runs {
		if h.started && !h.busy && (now.Sub(h.used) > t.Idle || !h.run.Alive()) {
			delete(t.runs, k)
			drop = append(drop, h.run)
		}
	}
	h := t.runs[key]
	if h != nil && h.busy {
		t.mu.Unlock()
		closeAll(drop)
		return r, in, &Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, Msg: "the conversation is answering another request"}
	}
	if h != nil {
		if in, ok := h.run.Conv().Follows(turn); ok && h.run.Alive() && fits(h.run) {
			h.busy, h.used = true, now
			t.mu.Unlock()
			closeAll(drop)
			return h.run, in, nil
		}
		delete(t.runs, key)
		drop = append(drop, h.run)
	}
	if len(t.runs) >= t.Max {
		oldest := ""
		for k, h := range t.runs {
			if h.started && !h.busy && (oldest == "" || h.used.Before(t.runs[oldest].used)) {
				oldest = k
			}
		}
		if oldest == "" {
			t.mu.Unlock()
			closeAll(drop)
			return r, in, &Refusal{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, Msg: "too many conversations are being answered"}
		}
		drop = append(drop, t.runs[oldest].run)
		delete(t.runs, oldest)
	}
	// Held while starting, so that no second request starts one too.
	startCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	slot := &held[R]{session: session, busy: true, used: now, ready: make(chan struct{}), cancel: cancel}
	defer close(slot.ready)
	t.runs[key] = slot
	t.starting.Add(1)
	t.mu.Unlock()
	defer t.starting.Done()
	// Ended before the next starts: a run resumed takes up where it was.
	closeWait(drop)

	r, in, err = start(startCtx)
	t.mu.Lock()
	current := t.runs[key] == slot
	if err != nil {
		if current {
			delete(t.runs, key)
		}
		t.mu.Unlock()
		return r, in, err
	}
	if !current || t.closing {
		if current {
			delete(t.runs, key)
		}
		t.mu.Unlock()
		r.Close()
		var zero R
		return zero, Input{}, ErrClosed
	}
	slot.run, slot.started = r, true
	t.mu.Unlock()
	return r, in, nil
}

// Release lets r go after a request; a request that did not end well ends
// it.
func (t *Runs[R]) Release(key string, r R, ok bool) {
	t.mu.Lock()
	h := t.runs[key]
	cur := h != nil && h.started && any(h.run) == any(r)
	if cur {
		h.busy, h.used = false, time.Now()
		if !ok {
			delete(t.runs, key)
		}
	}
	t.mu.Unlock()
	if !ok {
		r.Close()
	}
}

// CloseSession ends session's runs, busy ones too: its requests are over.
func (t *Runs[R]) CloseSession(session string) {
	t.mu.Lock()
	var drop []R
	var starting []<-chan struct{}
	for k, h := range t.runs {
		if h.session == session {
			delete(t.runs, k)
			if h.started {
				drop = append(drop, h.run)
			} else {
				h.cancel()
				starting = append(starting, h.ready)
			}
		}
	}
	t.mu.Unlock()
	closeWait(drop)
	for _, ready := range starting {
		<-ready
	}
}

// CloseAll ends every run and waits for them, and for runs starting, as
// the engine closes; Claim works again once it returns.
func (t *Runs[R]) CloseAll() {
	t.mu.Lock()
	t.closing = true
	var drop []R
	for _, h := range t.runs {
		if h.started {
			drop = append(drop, h.run)
		}
	}
	t.runs = nil
	t.mu.Unlock()
	closeWait(drop)
	t.starting.Wait()
	t.mu.Lock()
	t.closing = false
	t.mu.Unlock()
}

func closeAll[R Run](runs []R) {
	for _, r := range runs {
		go r.Close()
	}
}

func closeWait[R Run](runs []R) {
	var wg sync.WaitGroup
	for _, r := range runs {
		wg.Go(r.Close)
	}
	wg.Wait()
}
