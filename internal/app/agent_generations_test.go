package app

import (
	"context"
	"testing"
	"time"
)

func TestReplacedGenerationEndsWithItsLastLease(t *testing.T) {
	ctx := context.Background()
	g := newGenerations()
	first, _ := g.register(Offered{ID: "a"}, "1111111111111111")
	held, err := g.acquire(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	second, replaced := g.register(Offered{ID: "a"}, "2222222222222222")
	if replaced != first || second.N != 2 {
		t.Fatalf("replaced %v, now generation %d", replaced, second.N)
	}
	next, err := g.acquire(ctx, "a")
	if err != nil || next.generation != second {
		t.Fatalf("new work leased %v, %v", next, err)
	}
	select {
	case <-first.done:
		t.Fatal("a generation ended while a turn still held it")
	default:
	}
	held.release()
	held.release()
	<-first.done
	if g.retire("a"); g.current["a"] != nil {
		t.Fatal("a retired agent stays current")
	}
	if _, err := g.acquire(ctx, "a"); err == nil {
		t.Fatal("a retired agent was leased")
	}
	next.release()
	<-second.done
}

func TestGateHoldsNewWorkUntilLifted(t *testing.T) {
	ctx := context.Background()
	g := newGenerations()
	g.register(Offered{ID: "a"}, "")
	running, _ := g.acquire(ctx, "a")
	_, lift, err := g.gate("a")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.gate("a"); err == nil {
		t.Fatal("two operations held one agent")
	}
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err := g.acquire(short, "a"); err == nil {
		t.Fatal("new work leased a gated agent")
	}
	running.release()
	waiting := make(chan error, 1)
	go func() {
		l, err := g.acquire(ctx, "a")
		if err == nil {
			l.release()
		}
		waiting <- err
	}()
	lift()
	if err := <-waiting; err != nil {
		t.Fatalf("work held at the gate did not run after it: %v", err)
	}
}
