package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

// exitAnswer has the borrower ask Exit bridge p, as an agent's turn does,
// and keeps what reaches the agent.
type exitAnswer struct {
	mu     sync.Mutex
	events []*apppb.BridgeEvent
}

func (r *exitAnswer) send(e *apppb.BridgeEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}

func (r *exitAnswer) text() (text string, failed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		text += e.GetText()
		failed = failed || e.GetError() != nil
	}
	return text, failed
}

func exitTurn(text string) *apppb.BridgeTurn {
	return &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: text}}}}
}

// An Exit restarting for an update refuses runs for a while: the borrower
// tries again until it is back, and the agent sees only a slower answer.
func TestExitRunIsTriedAgainUntilTheExitIsBack(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	host := f.host.current.Load()
	host.Drain()
	time.AfterFunc(1500*time.Millisecond, host.Resume)
	var got exitAnswer
	if err := asking.app.answerBridge(asking.ctx, p, "", exitTurn("hello"), got.send); err != nil {
		t.Fatal(err)
	}
	if text, failed := got.text(); failed || !strings.Contains(text, "hello") {
		t.Fatalf("answer %q, failed %v", text, failed)
	}
}

// Once any of the answer reached the agent, a run that ends is not tried
// again: the agent would see it twice.
func TestExitRunIsNotTriedAgainAfterAnswering(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	engine := f.app.agent("gate").(*caller)
	var got exitAnswer
	if err := asking.app.answerBridge(asking.ctx, p, "", exitTurn("drop"), got.send); err != nil {
		t.Fatal(err)
	}
	if text, failed := got.text(); !failed || !strings.Contains(text, "drop") || engine.served.Load() != 1 {
		t.Fatalf("answer %q, failed %v, served %d", text, failed, engine.served.Load())
	}
}

// A turn cancelled while the Exit is away stops waiting for it at once.
func TestCancelledRunStopsWaitingForTheExit(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	f.host.current.Load().Drain()
	ctx, cancel := context.WithCancel(asking.ctx)
	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	var got exitAnswer
	_ = asking.app.answerBridge(ctx, p, "", exitTurn("hello"), got.send)
	if waited := time.Since(start); waited > 2*time.Second {
		t.Fatalf("waited %v after the turn was cancelled", waited)
	}
	if text, _ := got.text(); text != "" {
		t.Fatalf("a cancelled turn answered %q", text)
	}
}
