package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// gatedExitEngine answers "ab", waits for its gate, then "c" and a stop.
type gatedExitEngine struct {
	*caller
	gate, stopped chan struct{}
	served        atomic.Int32
}

func (e *gatedExitEngine) Serve(ctx context.Context, _ BridgeCaller, _ *Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	e.served.Add(1)
	for _, s := range []string{"a", "b"} {
		if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: s}}); err != nil {
			return err
		}
	}
	select {
	case <-e.gate:
	case <-ctx.Done():
		close(e.stopped)
		return ctx.Err()
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "c"}}); err != nil {
		return err
	}
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
}

func gatedExit(t *testing.T) (*exitFixture, *gatedExitEngine, func() *state.Client) {
	f := exitHost(t)
	kp, share, _ := f.redeem(t)
	e := &gatedExitEngine{caller: f.app.agent("gate").(*caller), gate: make(chan struct{}), stopped: make(chan struct{})}
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic gated engine", Agent: e}, "")
	return f, e, func() *state.Client { return f.client(t, kp, share) }
}

// cutExitLinks drops every connection the Exit holds, as a link breaking.
func (f *exitFixture) cutExitLinks() {
	for {
		select {
		case c := <-f.connections:
			_ = c.Close()
		default:
			return
		}
	}
}

// collect passes an answer's text on, cutting the links after the
// second event when cut is set.
func collect(text *strings.Builder, cut func()) func(*apppb.BridgeEvent) error {
	n := 0
	return func(e *apppb.BridgeEvent) error {
		text.WriteString(e.GetText())
		if e.GetStop() != nil {
			text.WriteString(".")
		}
		if n++; n == 2 && cut != nil {
			cut()
		}
		return nil
	}
}

var resumeTurn = &apppb.BridgeTurn{Conversation: "synthetic", Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}}

// A link that drops mid-answer does not end the Exit's turn: the
// requester reaches the Exit again and goes on from where it broke, the
// whole answer passed on once, the model asked once.
func TestALinkDroppedMidAnswerIsResumed(t *testing.T) {
	f, e, client := gatedExit(t)
	var text strings.Builder
	redial := func(context.Context) (*state.Client, func(), error) { return client(), func() {}, nil }
	err := exchangeBridge(f.ctx, client(), redial, &apppb.EngineOpen{Agent: "gate"}, resumeTurn,
		collect(&text, func() { f.cutExitLinks(); close(e.gate) }), func(err error) error { return err })
	if err != nil || text.String() != "abc." {
		t.Fatalf("answer %q, err %v", text.String(), err)
	}
	if n := e.served.Load(); n != 1 {
		t.Fatalf("the engine answered %d times", n)
	}
}

// A requester that gave up when its link dropped, and is asked the same
// turn again, is answered at once from what the Exit finished meanwhile.
func TestATurnAskedAgainIsAnsweredFromTheKeptAnswer(t *testing.T) {
	f, e, client := gatedExit(t)
	var first strings.Builder
	err := exchangeBridge(f.ctx, client(), nil, &apppb.EngineOpen{Agent: "gate"}, resumeTurn,
		collect(&first, f.cutExitLinks), func(err error) error { return err })
	if err == nil || first.String() != "ab" {
		t.Fatalf("first answer %q, err %v", first.String(), err)
	}
	close(e.gate)
	var again strings.Builder
	err = exchangeBridge(f.ctx, client(), nil, &apppb.EngineOpen{Agent: "gate"}, resumeTurn,
		collect(&again, nil), func(err error) error { return err })
	if err != nil || again.String() != "abc." {
		t.Fatalf("answer asked again %q, err %v", again.String(), err)
	}
	if n := e.served.Load(); n != 1 {
		t.Fatalf("the engine answered %d times", n)
	}
	// Given whole, it is forgotten: asked a third time, the model answers.
	var third strings.Builder
	err = exchangeBridge(f.ctx, client(), nil, &apppb.EngineOpen{Agent: "gate"}, resumeTurn,
		collect(&third, nil), func(err error) error { return err })
	if err != nil || third.String() != "abc." || e.served.Load() != 2 {
		t.Fatalf("third answer %q, served %d, err %v", third.String(), e.served.Load(), err)
	}
}

// A requester that stops, as its agent's user does, stops the Exit's
// turn; nothing of it is kept to resume.
func TestARequesterStoppingEndsTheExitTurn(t *testing.T) {
	f, e, client := gatedExit(t)
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	var text strings.Builder
	_ = exchangeBridge(ctx, client(), nil, &apppb.EngineOpen{Agent: "gate"}, resumeTurn,
		collect(&text, cancel), func(err error) error { return err })
	select {
	case <-e.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the Exit's turn went on after its requester stopped")
	}
	turn, err := proto.Marshal(resumeTurn)
	if err != nil {
		t.Fatal(err)
	}
	ch, _, err := reattach(f.ctx, func(context.Context) (*state.Client, func(), error) { return client(), func() {}, nil },
		&apppb.EngineOpen{Agent: "gate"}, turn, 2, time.Now().Add(5*time.Second))
	if err == nil {
		err, _ = answerOn(f.ctx, ch, new(int), func(*apppb.BridgeEvent) error { return nil })
	}
	var failure *state.Failure
	if !errors.As(err, &failure) || failure.Code != "gone" {
		t.Fatalf("resuming a stopped answer: %v", err)
	}
}
