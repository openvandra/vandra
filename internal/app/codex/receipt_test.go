package codex

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// receipting is a recorder that keeps the execution receipts it is given,
// and those given after the turn was shown or its level applied.
type receipting struct {
	*recorder
	rmu      sync.Mutex
	receipts []string
	before   []string
}

func (r *receipting) Receipt(id string) error {
	r.mu.Lock()
	told := len(r.live) + r.applied + len(r.asked)
	r.mu.Unlock()
	r.rmu.Lock()
	defer r.rmu.Unlock()
	r.receipts = append(r.receipts, id)
	if told > 0 {
		r.before = append(r.before, id)
	}
	return nil
}

func (r *receipting) given() ([]string, []string) {
	r.rmu.Lock()
	defer r.rmu.Unlock()
	return slices.Clone(r.receipts), slices.Clone(r.before)
}

func TestATurnIsAcknowledgedWithCodexsThreadAndTurn(t *testing.T) {
	a, _ := newServer(t)
	r := &receipting{recorder: &recorder{}}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	got, before := r.given()
	if want := receipt(r.bound[0], "turn-1"); !slices.Equal(got, []string{want}) || !app.ValidReceipt(want) {
		t.Fatalf("receipts %v, want %s", got, want)
	}
	// Given before the level is applied and anything of the turn shown.
	if len(before) != 0 {
		t.Fatalf("acknowledged after the turn was told: %v", before)
	}
}

func TestOnlyTheAcknowledgedCodexTurnIsFollowedAgain(t *testing.T) {
	a, s := newServer(t)
	began := make(chan struct{}, 1)
	r := &receipting{recorder: &recorder{onLive: func() {
		select {
		case began <- struct{}{}:
		default:
		}
	}}}
	c, stop := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	ref := session
	ref.Turn = "synthetic-session/1"
	go func() { errc <- a.Turn(c, ref, app.Prompt{Text: "stubborn"}, r) }()
	<-began
	stop(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v", err)
	}
	a.Close()
	ref.Native = r.bound[0]
	acked, _ := r.given()
	next := nextNode(t, a)

	other := ref
	other.Receipt = receipt(ref.Native, "turn-0")
	o := &receipting{recorder: &recorder{}}
	if err := next.Reattach(ctx(t), other, o); !errors.Is(err, app.ErrReceiptMismatch) {
		t.Fatalf("another execution's turn was followed: %v", err)
	}
	got, _ := o.given()
	if len(got) != 0 || len(o.accounts) != 0 || len(o.live) != 0 {
		t.Fatalf("another execution's turn was told %v %v %v", got, o.accounts, o.live)
	}
	s.mu.Lock()
	interrupts := len(s.interrupts)
	s.mu.Unlock()
	if interrupts != 0 || s.activeTurn() == "" {
		t.Fatal("another execution's turn was interrupted")
	}

	same := ref
	same.Receipt = acked[0]
	f := &receipting{recorder: &recorder{}}
	from := len(methodsAfter(s, 0))
	errc = make(chan error, 1)
	go func() { errc <- next.Reattach(ctx(t), same, f) }()
	for !slices.Contains(methodsAfter(s, from), "thread/turns/list") {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	s.done(s.activeTurn(), "completed", "")
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	got, before := f.given()
	if !slices.Equal(got, acked) || len(before) != 0 {
		t.Fatalf("followed again with %v, after telling %v", got, before)
	}
}

func TestATurnStartedWithoutAnIDIsNeverAcknowledged(t *testing.T) {
	a, s := newServer(t)
	s.unnamed = true
	r := &receipting{recorder: &recorder{}}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, r); !errors.Is(err, errNoTurnID) {
		t.Fatalf("the turn ended with %v", err)
	}
	if got, _ := r.given(); len(got) != 0 || r.applied != 0 {
		t.Fatalf("acknowledged %v, applied %d", got, r.applied)
	}
}

func TestATurnListedLastIsNotFollowedWhileAnotherRuns(t *testing.T) {
	t.Run("named", func(t *testing.T) { listedLast(t, false, nil) })
	// No view lists the turn that runs.
	t.Run("unnamed", func(t *testing.T) { listedLast(t, true, nil) })
	// Nor does the thread's status say that none does.
	t.Run("no status", func(t *testing.T) { listedLast(t, true, map[string]any{"id": "thr-1"}) })
	for _, status := range []string{"synthetic", "systemError"} {
		t.Run(status, func(t *testing.T) {
			listedLast(t, true, map[string]any{"id": "thr-1", "status": map[string]any{"type": status}})
		})
	}
}

// A turn that ended just after its thread was resumed is told as it ended.
func TestATurnEndingAsItsThreadIsResumedIsFollowedAgain(t *testing.T) {
	a, s := newServer(t)
	ref := session
	ref.Turn = "synthetic-session/1"
	r := &receipting{recorder: &recorder{}}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	acked, _ := r.given()
	ref.Native, ref.Receipt = r.bound[0], acked[0]
	a.Close()
	s.mu.Lock()
	s.wasActive = true
	s.mu.Unlock()
	f := &receipting{recorder: &recorder{}}
	if err := nextNode(t, a).Reattach(ctx(t), ref, f); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.given(); !slices.Equal(got, acked) {
		t.Fatalf("followed again with %v, acknowledged %v", got, acked)
	}
}

// Another turn started while the thread's turns were being listed, as the
// list still says the first runs.
func TestATurnListedAsAnotherStartsIsNotFollowed(t *testing.T) {
	a, s := newServer(t)
	ref := session
	ref.Turn = "synthetic-session/1"
	r := &receipting{recorder: &recorder{}}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	acked, _ := r.given()
	ref.Native, ref.Receipt = r.bound[0], acked[0]
	a.Close()
	s.mu.Lock()
	s.active = "turn-2"
	s.listed, s.stale = map[string]any{"id": "turn-1", "status": "inProgress"}, true
	s.onList = func() {
		s.notify("turn/started", map[string]any{"turn": map[string]any{"id": "turn-2", "status": "inProgress"}})
	}
	s.mu.Unlock()
	f := &receipting{recorder: &recorder{}}
	if err := nextNode(t, a).Reattach(ctx(t), ref, f); !errors.Is(err, app.ErrReceiptMismatch) {
		t.Fatalf("the turn before was followed: %v", err)
	}
	if got, _ := f.given(); len(got) != 0 || len(f.accounts) != 0 || len(f.live) != 0 {
		t.Fatalf("told %v %v %v", got, f.accounts, f.live)
	}
}

// A turn that moves to a fresh thread with its provider is acknowledged as
// that thread's, and followed again there.
func TestATurnHandedOffIsAcknowledgedOnItsNewThread(t *testing.T) {
	a, s := newServer(t)
	began := make(chan struct{}, 1)
	r := &receipting{recorder: &recorder{onLive: func() {
		select {
		case began <- struct{}{}:
		default:
		}
	}}}
	ref := handingOff()
	c, stop := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a.Turn(c, ref, app.Prompt{Text: "stubborn"}, r) }()
	<-began
	stop(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v", err)
	}
	a.Close()
	acked, before := r.given()
	if !slices.Equal(r.handoffs, []string{"thr-1"}) || !slices.Equal(acked, []string{receipt("thr-1", "turn-1")}) || len(before) != 0 {
		t.Fatalf("handed off to %v, acknowledged %v, after telling %v", r.handoffs, acked, before)
	}
	ref.Native, ref.Receipt = "thr-1", acked[0]
	s.done("turn-1", "completed", "")
	f := &receipting{recorder: &recorder{}}
	if err := nextNode(t, a).Reattach(ctx(t), ref, f); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.given(); !slices.Equal(got, acked) {
		t.Fatalf("followed again with %v", got)
	}
}

// Whether a turn handed off was refused, or may have started, it has no
// receipt; only one refused goes back to its earlier thread.
func TestATurnHandedOffButNotKnownToStartHasNoReceipt(t *testing.T) {
	for name, tc := range map[string]struct {
		set       func(*server)
		rollbacks []string
	}{
		"refused": {func(s *server) { s.turnStartError = &rpcError{Code: -32602, Message: "invalid model"} }, []string{"thr-old"}},
		"dropped": {func(s *server) { s.turnStartDrop = true }, nil},
		"unnamed": {func(s *server) { s.unnamed = true }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			a, s := newServer(t)
			tc.set(s)
			r := &receipting{recorder: &recorder{}}
			if err := a.Turn(ctx(t), handingOff(), app.Prompt{Text: "hi"}, r); err == nil {
				t.Fatal("the turn succeeded")
			}
			if got, _ := r.given(); len(got) != 0 || r.applied != 0 {
				t.Fatalf("acknowledged %v, applied %d", got, r.applied)
			}
			if !slices.Equal(r.handoffs, []string{"thr-1"}) || !slices.Equal(r.rollbacks, tc.rollbacks) {
				t.Fatalf("handed off %v, rolled back %v", r.handoffs, r.rollbacks)
			}
		})
	}
}

// handingOff is a turn of a session whose thread is of another provider.
func handingOff() app.SessionRef {
	ref := session
	ref.Native, ref.Turn = "thr-old", "s/1"
	ref.Provider = &app.Provider{ID: "p", BaseURL: "https://p.example.invalid/v1", SecretFile: "/synthetic/p"}
	return ref
}

func listedLast(t *testing.T, stale bool, read map[string]any) {
	a, s := newServer(t)
	first := session
	first.Turn = "synthetic-session/1"
	r := &receipting{recorder: &recorder{}}
	if err := a.Turn(ctx(t), first, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	acked, _ := r.given()
	first.Native = r.bound[0]
	first.Receipt = acked[0]
	// Another turn runs on, left by a Node that stopped.
	second := first
	second.Turn, second.Receipt = "synthetic-session/2", ""
	began := make(chan struct{}, 1)
	o := &recorder{onLive: func() {
		select {
		case began <- struct{}{}:
		default:
		}
	}}
	c, stop := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a.Turn(c, second, app.Prompt{Text: "stubborn"}, o) }()
	<-began
	stop(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v", err)
	}
	a.Close()
	running := s.activeTurn()
	// The first is listed last, as before the second started.
	s.mu.Lock()
	s.listed, s.stale = map[string]any{"id": "turn-1", "status": "completed"}, stale
	s.read = read
	s.mu.Unlock()
	f := &receipting{recorder: &recorder{}}
	if err := nextNode(t, a).Reattach(ctx(t), first, f); !errors.Is(err, app.ErrReceiptMismatch) {
		t.Fatalf("a turn listed last was followed while another ran: %v", err)
	}
	if got, _ := f.given(); len(got) != 0 || len(f.live) != 0 {
		t.Fatalf("told %v %v", got, f.live)
	}
	s.mu.Lock()
	interrupts := len(s.interrupts)
	s.mu.Unlock()
	if interrupts != 0 || running == "" || s.activeTurn() != running {
		t.Fatal("the running turn was touched")
	}
}
