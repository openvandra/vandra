package codex

import (
	"context"
	"errors"
	"github.com/openvandra/vandra/internal/app"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func methodsAfter(s *server, from int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.methods[from:])
}

// startHanging runs a turn that Codex keeps running, and returns once it
// has begun.
func startHanging(t *testing.T, a *Agent, prompt string) (<-chan error, *recorder) {
	t.Helper()
	began := make(chan struct{})
	var once sync.Once
	r := &recorder{onLive: func() { once.Do(func() { close(began) }) }}
	errc := make(chan error, 1)
	go func() { errc <- a.Turn(ctx(t), session, app.Prompt{Text: prompt}, r) }()
	<-began
	return errc, r
}

// A turn left running when the connection dropped is ended before the next
// prompt, which would otherwise be added to that turn.
func TestStaleTurnIsEndedBeforeTheNext(t *testing.T) {
	a, s := newServer(t)
	errc, r := startHanging(t, a, "hang")
	a.Close()
	if err := <-errc; err == nil {
		t.Fatal("turn survived its connection")
	}
	bound := session
	bound.Native = r.bound[0]
	from := len(methodsAfter(s, 0))
	r2 := &recorder{}
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r2); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(methodsAfter(s, from), ",")
	if got != "initialize,account/read,config/read,thread/read,thread/resume,thread/turns/list,turn/interrupt,skills/list,config/read,turn/start" {
		t.Fatalf("methods %s", got)
	}
	if !slices.Contains(r2.live, "m-turn-2=agent:Hello") {
		t.Fatalf("live %q", r2.live)
	}
}

func TestStaleTurnThatWillNotEndRefusesTheNext(t *testing.T) {
	grace := interruptGrace
	interruptGrace = 100 * time.Millisecond
	t.Cleanup(func() { interruptGrace = grace })
	a, s := newServer(t)
	errc, r := startHanging(t, a, "stubborn")
	a.Close()
	if err := <-errc; err == nil {
		t.Fatal("turn survived its connection")
	}
	bound := session
	bound.Native = r.bound[0]
	from := len(methodsAfter(s, 0))
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); !errors.Is(err, errBusy) {
		t.Fatalf("got %v", err)
	}
	if slices.Contains(methodsAfter(s, from), "turn/start") {
		t.Fatal("prompt sent into the running turn")
	}
}

// A turn whose Output fails stops being followed, and Codex is told to end
// it rather than carry on unwatched.
func TestLeavingATurnEarlyInterruptsIt(t *testing.T) {
	a, s := newServer(t)
	r := &recorder{failLive: errors.New("store full")}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "hang"}, r); err == nil {
		t.Fatal("turn succeeded")
	}
	waitFor(t, func() bool { return slices.Contains(methodsAfter(s, 0), "turn/interrupt") })
}

// Cancelling while turn/start is in flight still learns the turn's id, so
// the turn that may have started is interrupted.
func TestCancelDuringStartInterrupts(t *testing.T) {
	a, s := newServer(t)
	s.startDelay = make(chan struct{})
	c, cancel := context.WithCancel(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- a.Turn(c, session, app.Prompt{Text: "hang"}, &recorder{}) }()
	waitFor(t, func() bool { return slices.Contains(methodsAfter(s, 0), "turn/start") })
	cancel()
	close(s.startDelay)
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if !slices.Contains(methodsAfter(s, 0), "turn/interrupt") {
		t.Fatalf("methods %q", methodsAfter(s, 0))
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
