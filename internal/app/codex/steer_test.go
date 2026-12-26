package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func TestSteerLostReplyIsNotARefusal(t *testing.T) {
	p := &pipe{in: make(chan []byte), out: make(chan []byte), done: make(chan struct{})}
	a := &Agent{}
	defer a.running(session.ID, &turn{r: newRPC(p), thread: "thread", id: "turn"})()
	go func() {
		<-p.out
		_ = p.close()
	}()
	if err := a.Steer(ctx(t), session, app.Prompt{Text: "once"}); err != app.ErrSteerUnconfirmed {
		t.Fatalf("lost receipt classified as %v", err)
	}
}

// Once the caller is waiting for a reply, hold any subsequent cancellation
// check until the turn has ended, even if the caller resumes immediately.
type endingTurnContext struct {
	context.Context
	waiting bool
}

func (ctx *endingTurnContext) Err() error {
	if ctx.waiting {
		<-ctx.Done()
	}
	return ctx.Context.Err()
}

func TestSteerKeepsAcknowledgmentAtTurnEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		agent, wire := planConnection()
		defer agent.rpc.close()
		defer agent.running(session.ID, &turn{r: agent.rpc, thread: "thread", id: "turn"})()
		delivery, cancel := context.WithCancel(t.Context())
		defer cancel()
		ctx := &endingTurnContext{Context: delivery}
		done := make(chan error, 1)
		go func() { done <- agent.Steer(ctx, session, app.Prompt{Text: "more"}) }()
		var request message
		if err := json.Unmarshal(<-wire.out, &request); err != nil || request.Method != "turn/steer" {
			t.Fatalf("steer request: %v, %v", request, err)
		}
		synctest.Wait() // The reply will go directly to the waiting select.
		ctx.waiting = true
		agent.rpc.reply(message{ID: request.ID, Result: []byte(`{"turnId":"turn"}`)})
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("lost steering acknowledgment: %v", err)
		}
	})
}

// Words given to a running turn go to Codex as a steer of that turn, and
// none are taken once it has ended.
func TestSteeringGivesTheRunningTurnMoreWords(t *testing.T) {
	a, s := newServer(t)
	if err := a.Steer(ctx(t), session, app.Prompt{Text: "early"}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("steering no turn: %v", err)
	}
	c, cancel := context.WithCancel(ctx(t))
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Turn(c, session, app.Prompt{Text: "hang"}, &recorder{}) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := a.Steer(ctx(t), session, app.Prompt{Text: "and more"})
		if err == nil {
			break
		}
		if !errors.Is(err, app.ErrNoTurn) || time.Now().After(deadline) {
			t.Fatalf("steering: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	steers := s.steers
	s.mu.Unlock()
	if len(steers) != 1 || steers[0]["expectedTurnId"] != "turn-1" || !strings.Contains(fmt.Sprint(steers[0]["input"]), "and more") {
		t.Fatalf("steered %v", steers)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("the stopped turn ended as if it completed")
	}
	if err := a.Steer(ctx(t), session, app.Prompt{Text: "late"}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("steering an ended turn: %v", err)
	}
}
