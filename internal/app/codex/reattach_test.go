package codex

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// detachDuring starts prompt as a turn and stops the Node for a while once
// the turn shows something; it returns the session as bound.
func detachDuring(t *testing.T, a *Agent, s app.SessionRef, prompt string) app.SessionRef {
	t.Helper()
	began := make(chan struct{}, 1)
	r := &recorder{onLive: func() {
		select {
		case began <- struct{}{}:
		default:
		}
	}}
	c, stop := context.WithCancelCause(ctx(t))
	errc := make(chan error, 1)
	s.Turn = "synthetic-session/1"
	go func() { errc <- a.Turn(c, s, app.Prompt{Text: prompt}, r) }()
	<-began
	stop(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("the turn ended with %v", err)
	}
	a.Close()
	s.Native = r.bound[0]
	return s
}

// nextNode is the Agent of a Node started after a's stopped.
func nextNode(t *testing.T, a *Agent) *Agent {
	n := &Agent{Home: a.Home, dial: a.dial}
	t.Cleanup(n.Close)
	return n
}

func (s *server) activeTurn() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active
}

func TestADetachedTurnCarriesOnAndIsFollowedAgain(t *testing.T) {
	a, s := newServer(t)
	bound := detachDuring(t, a, session, "stubborn")
	s.mu.Lock()
	interrupts := len(s.interrupts)
	s.mu.Unlock()
	if interrupts != 0 {
		t.Fatal("the turn was interrupted")
	}
	turn := s.activeTurn()
	if turn == "" {
		t.Fatal("the turn is not running")
	}
	from := len(methodsAfter(s, 0))
	errc := make(chan error, 1)
	go func() { errc <- nextNode(t, a).Reattach(ctx(t), bound, &recorder{}) }()
	for !slices.Contains(methodsAfter(s, from), "thread/resume") {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	s.done(turn, "completed", "")
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestATurnThatEndedMeanwhileEndsAsItDid(t *testing.T) {
	a, s := newServer(t)
	bound := detachDuring(t, a, session, "stubborn")
	s.done(s.activeTurn(), "failed", "model unavailable")
	err := nextNode(t, a).Reattach(ctx(t), bound, &recorder{})
	if err == nil || !strings.Contains(err.Error(), "model unavailable") {
		t.Fatalf("got %v", err)
	}
}

func TestNoThreadNoTurn(t *testing.T) {
	a, _ := newServer(t)
	if err := a.Reattach(ctx(t), session, &recorder{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("got %v", err)
	}
}

// A Node that stopped before starting its turn left none to follow, even
// though the thread ran turns before.
func TestATurnNeverStartedIsNotTakenForTheOneBefore(t *testing.T) {
	a, _ := newServer(t)
	r := &recorder{}
	first := session
	first.Turn = "synthetic-session/1"
	if err := a.Turn(ctx(t), first, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	next := first
	next.Native, next.Turn = r.bound[0], "synthetic-session/2"
	if err := nextNode(t, a).Reattach(ctx(t), next, &recorder{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("got %v", err)
	}
}

// A provider selected for the next turn must not replace or end the turn
// that survived the Node, which still runs with its original provider.
func TestReattachKeepsATurnRunningOnItsEarlierProvider(t *testing.T) {
	a, server := newServer(t)
	original := session
	original.Provider = &app.Provider{ID: "a", BaseURL: "https://example.invalid/a", SecretFile: "/synthetic/a"}
	bound := detachDuring(t, a, original, "stubborn")
	server.held = providerID(original.Provider)
	bound.Provider = &app.Provider{ID: "b", BaseURL: "https://example.invalid/b", SecretFile: "/synthetic/b"}
	turn := server.activeTurn()
	n := nextNode(t, a)
	from := len(methodsAfter(server, 0))
	errc := make(chan error, 1)
	go func() { errc <- n.Reattach(ctx(t), bound, &recorder{}) }()
	// Reattach reads both the active id and the latest turn's prompt id
	// before following notifications.
	waitFor(t, func() bool {
		methods := methodsAfter(server, from)
		count := 0
		for _, method := range methods {
			if method == "thread/turns/list" {
				count++
			}
		}
		return count >= 2
	})
	select {
	case err := <-errc:
		t.Fatalf("reattach ended before the turn: %v", err)
	default:
	}
	methods := methodsAfter(server, from)
	for _, method := range []string{"turn/interrupt", "thread/unsubscribe", "thread/fork", "turn/start"} {
		if slices.Contains(methods, method) {
			t.Fatalf("sent %s while reattaching: %v", method, methods)
		}
	}
	if server.activeTurn() != turn {
		t.Fatal("the running turn was replaced")
	}
	server.done(turn, "completed", "")
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

type compactOutput struct {
	*recorder
	boundTurn chan string
}

func (o compactOutput) BindTurn(id string) error {
	o.boundTurn <- id
	return nil
}

func TestDetachedCompactionUsesItsNativeTurn(t *testing.T) {
	t.Run("before turn id", func(t *testing.T) { detachedCompaction(t, true) })
	t.Run("after turn id", func(t *testing.T) { detachedCompaction(t, false) })
}

func detachedCompaction(t *testing.T, early bool) {
	a, s := newServer(t)
	prov := &app.Provider{ID: "p", Name: "Relay", BaseURL: "https://p.example.invalid/v1", SecretFile: "/synthetic/p"}
	s.threadProviders = map[string]string{"thr-1": providerID(prov)}
	ref := session
	ref.Native, ref.Turn, ref.Provider = "thr-1", "synthetic-session/1", prov
	parent := ctx(t)
	c, stop := context.WithCancelCause(parent)
	defer stop(nil)
	s.compact = func(m message) {
		s.reply(m, map[string]any{})
		if early {
			stop(app.ErrDetached)
		}
		s.notify("turn/started", map[string]any{"turn": map[string]any{"id": "summary"}})
	}
	out := compactOutput{&recorder{}, make(chan string, 1)}
	done := make(chan error, 1)
	go func() { done <- a.Compact(c, ref, out) }()
	select {
	case ref.NativeTurn = <-out.boundTurn:
	case <-parent.Done():
		t.Fatal("no turn id")
	}
	if !early {
		stop(app.ErrDetached)
	}
	if err := <-done; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach: %v", err)
	}
	if slices.Contains(methodsAfter(s, 0), "turn/interrupt") {
		t.Fatal("compaction interrupted on detach")
	}
	s.done("summary", "completed", "")
	a.Close()
	n := nextNode(t, a)
	if err := n.Reattach(ctx(t), ref, &recorder{}); err != nil {
		t.Fatal(err)
	}
	ref.NativeTurn = "another"
	if err := n.Reattach(ctx(t), ref, &recorder{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("wrong turn: %v", err)
	}
}
