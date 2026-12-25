package claude

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// receipting is a recorder that keeps the execution receipts it is given.
type receipting struct {
	*recorder
	mu        sync.Mutex
	receipts  []string
	onReceipt func(string)
	// fail, set, refuses each receipt.
	fail error
}

func (r *receipting) Receipt(id string) error {
	if r.onReceipt != nil {
		r.onReceipt(id)
	}
	if r.fail != nil {
		return r.fail
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.receipts = append(r.receipts, id)
	return nil
}

func (r *receipting) given() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.receipts)
}

func TestATurnIsAcknowledgedOnlyOnceItsReceiptIsPersisted(t *testing.T) {
	h := heldHarness(t)
	socket, err := h.agent.socket(h.ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := &receipting{recorder: &recorder{h: h}}
	r.onReceipt = func(id string) {
		if held, err := agentprocess.ReadReceipt(socket); err != nil || held != id || !app.ValidReceipt(id) {
			t.Errorf("acknowledged %q with %q persisted (%v)", id, held, err)
		}
		if len(r.got) != 0 {
			t.Errorf("the turn showed %v before it was acknowledged", r.got)
		}
	}
	if err := h.agent.Turn(ctx(t), h.ref, app.Prompt{Text: "hello"}, r); err != nil {
		t.Fatal(err)
	}
	// The process at rest answers for no execution.
	if held, err := agentprocess.ReadReceipt(socket); err != nil || held != "" {
		t.Fatalf("a process at rest holds %q (%v)", held, err)
	}
	// The next turn on the kept process is another execution.
	r.got = nil
	if err := h.agent.Turn(ctx(t), h.ref, app.Prompt{Text: "hello"}, r); err != nil {
		t.Fatal(err)
	}
	if got := r.given(); len(got) != 2 || got[0] == got[1] {
		t.Fatalf("receipts %v", got)
	}
	// A compaction is not a turn to acknowledge.
	c := &receipting{recorder: &recorder{h: h}}
	if err := h.agent.Compact(ctx(t), h.ref, c); err != nil {
		t.Fatal(err)
	}
	if got := c.given(); len(got) != 0 {
		t.Fatalf("a compaction gave receipts %v", got)
	}
}

func TestOnlyTheAcknowledgedExecutionIsFollowedAgain(t *testing.T) {
	h := heldHarness(t)
	r := &receipting{recorder: &recorder{h: h}}
	c, stop := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- h.agent.Turn(c, h.ref, app.Prompt{Text: "linger-long"}, r) }()
	deadline := time.Now().Add(5 * time.Second)
	for !h.logged("lingering")() {
		if time.Now().After(deadline) {
			t.Fatal("the turn never got there")
		}
		time.Sleep(5 * time.Millisecond)
	}
	stop(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v", err)
	}
	h.agent.Close()
	acked := r.given()
	if len(acked) != 1 {
		t.Fatalf("receipts %v", acked)
	}
	next := h.nextNode()

	other := h.ref
	other.Receipt = agentprocess.NewReceipt()
	o := &receipting{recorder: &recorder{h: h}}
	if err := next.Reattach(ctx(t), other, o); !errors.Is(err, app.ErrReceiptMismatch) {
		t.Fatalf("another execution's turn was followed: %v", err)
	}
	if len(o.given()) != 0 || len(o.got) != 0 {
		t.Fatalf("another execution's turn was told %v %v", o.given(), o.got)
	}

	same := h.ref
	same.Receipt = acked[0]
	f := &receipting{recorder: &recorder{h: h}}
	f.onReceipt = func(string) {
		if len(f.got) != 0 {
			t.Errorf("the turn showed %v before its receipt", f.got)
		}
	}
	if err := next.Reattach(ctx(t), same, f); err != nil {
		t.Fatal(err)
	}
	if got := f.given(); !slices.Equal(got, acked) || len(f.got) == 0 {
		t.Fatalf("followed again with %v, shown %v", got, f.got)
	}
	// Ended, its process at rest is no longer that execution.
	if err := next.Reattach(ctx(t), same, &receipting{recorder: &recorder{h: h}}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("a process at rest was followed: %v", err)
	}
}

func TestATurnNotAcknowledgedLeavesNoReceiptAndSendsNothing(t *testing.T) {
	h := heldHarness(t)
	socket, err := h.agent.socket(h.ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("not kept")
	r := &receipting{recorder: &recorder{h: h}, fail: refused}
	if err := h.agent.Turn(ctx(t), h.ref, app.Prompt{Text: "hello"}, r); !errors.Is(err, refused) {
		t.Fatalf("the turn ended with %v", err)
	}
	if held, err := agentprocess.ReadReceipt(socket); err != nil || held != "" {
		t.Fatalf("left %q (%v)", held, err)
	}
	if len(r.got) != 0 {
		t.Fatalf("the turn showed %v", r.got)
	}
	// The process rests for the next turn, the refused prompt never sent.
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	if n := slices.Index(h.transcript(), "user:hello"); n < 0 || slices.Contains(h.transcript()[n+1:], "user:hello") {
		t.Fatalf("transcript %v", h.transcript())
	}
}

func TestACrashBetweenAcknowledgingAndPromptingFollowsNothing(t *testing.T) {
	h := heldHarness(t)
	socket, err := h.agent.socket(h.ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := &receipting{recorder: &recorder{h: h}}
	// The Node vanishes once the receipt is acknowledged, before the
	// prompt is sent.
	r.onReceipt = func(string) {
		h.crash()
		runtime.Goexit()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = h.agent.Turn(ctx(t), h.ref, app.Prompt{Text: "hello"}, r)
	}()
	<-done
	acked, err := agentprocess.ReadReceipt(socket)
	if err != nil || !app.ValidReceipt(acked) {
		t.Fatalf("acknowledged %q (%v)", acked, err)
	}
	ref := h.ref
	ref.Receipt = acked
	o := &receipting{recorder: &recorder{h: h}}
	if err := h.nextNode().Reattach(ctx(t), ref, o); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("a turn never prompted was followed: %v", err)
	}
	if len(o.given()) != 0 || len(o.got) != 0 {
		t.Fatalf("told %v %v", o.given(), o.got)
	}
	if held, err := agentprocess.ReadReceipt(socket); err != nil || held != "" {
		t.Fatalf("left %q (%v)", held, err)
	}
}

func TestAProcessAtRestIsLeftAloneWhateverReceiptLies(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	socket, err := h.agent.socket(h.ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	// As if the Node died between acknowledging a turn and sending it.
	stale := agentprocess.NewReceipt()
	if err := agentprocess.WriteReceipt(socket, stale); err != nil {
		t.Fatal(err)
	}
	ref := h.ref
	ref.Receipt = stale
	o := &receipting{recorder: &recorder{h: h}}
	if err := h.nextNode().Reattach(ctx(t), ref, o); !errors.Is(err, app.ErrReceiptMismatch) {
		t.Fatalf("a process at rest was followed: %v", err)
	}
	if len(o.given()) != 0 || len(o.got) != 0 {
		t.Fatalf("told %v %v", o.given(), o.got)
	}
	if held, err := agentprocess.ReadReceipt(socket); err != nil || held != "" {
		t.Fatalf("left %q (%v)", held, err)
	}
	held, err := agentprocess.Attach(ctx(t), socket)
	if err != nil {
		t.Fatalf("the process at rest was ended: %v", err)
	}
	held.Release()
}
