//go:build darwin || linux || windows

package agentprocess

import (
	"context"
	"errors"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// bounded has do done within half a minute, or tells where everything is.
func bounded(t *testing.T, what string, do func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		do()
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		all := make([]byte, 1<<20)
		t.Fatalf("%s is not done in 30 s:\n%s", what, all[:runtime.Stack(all, true)])
	}
}

// stick has step stand still, as Windows may have it, until loose is
// called, which sees to it that no connection is left behind.
func stick(t *testing.T, step string) (loose func()) {
	t.Helper()
	dial, ask, hang := dialSocket, askPeer, hangUp
	stuck := make(chan struct{})
	at := func(s string) {
		if s == step {
			<-stuck
		}
	}
	var mu sync.Mutex
	open := map[net.Conn]bool{}
	dialSocket = func(ctx context.Context, socket string) (net.Conn, error) {
		at("connecting")
		// It connects in the end, though nobody waits any more.
		c, err := dial(context.WithoutCancel(ctx), socket)
		if err == nil {
			mu.Lock()
			open[c] = true
			mu.Unlock()
		}
		return c, err
	}
	askPeer = func(c net.Conn) int {
		at("asking who serves it")
		return ask(c)
	}
	hangUp = func(c net.Conn) error {
		at("hanging up")
		mu.Lock()
		delete(open, c)
		mu.Unlock()
		return hang(c)
	}
	loose = sync.OnceFunc(func() {
		close(stuck)
		left := func() int {
			mu.Lock()
			defer mu.Unlock()
			return len(open) + stepsLeft()
		}
		for end := time.Now().Add(10 * time.Second); left() > 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("%d connections and steps are left, steps of %d sockets", left(), stepsLeft())
				break
			}
		}
		dialSocket, askPeer, hangUp = dial, ask, hang
	})
	t.Cleanup(loose)
	return loose
}

// stepsLeft is how many sockets have steps that have not come back.
func stepsLeft() int {
	asidesMu.Lock()
	defer asidesMu.Unlock()
	return len(asides)
}

// A socket that stands still for good, however often it is tried, takes
// nothing from the others: they are taken on, started and ended. Once full
// it says so at once, and works again when its steps have come back.
func TestAStuckSocketHoldsUpNoOther(t *testing.T) {
	h, spec := wedgedHolder(t)
	h.Release()
	old, oldSpec := wedgedHolder(t)
	old.Release()
	dial := dialSocket
	stuck := make(chan struct{})
	var late atomic.Int32
	dialSocket = func(ctx context.Context, socket string) (net.Conn, error) {
		if socket != spec.Socket {
			return dial(ctx, socket)
		}
		<-stuck
		c, err := dial(context.WithoutCancel(ctx), socket)
		if err == nil {
			late.Add(1)
		}
		return c, err
	}
	loose := sync.OnceFunc(func() {
		close(stuck)
		for end := time.Now().Add(10 * time.Second); stepsLeft() > 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("steps of %d sockets are left", stepsLeft())
				break
			}
		}
		dialSocket = dial
	})
	t.Cleanup(loose)
	for i := range 150 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		if _, err := Attach(ctx, spec.Socket); err == nil {
			t.Fatal("attached")
		} else if full := !errors.Is(err, context.DeadlineExceeded); full != (i >= maxAside) {
			t.Fatalf("try %d: %v", i+1, err)
		}
		cancel()
	}
	if !Stuck(spec.Socket) || Stuck(oldSpec.Socket) {
		t.Fatal("it is not told which is stuck")
	}
	startedSpec := echoSpec(t)
	bounded(t, "the others", func() {
		if err := ForceSocket(context.Background(), oldSpec.Socket); err != nil {
			t.Errorf("ending: %v", err)
		}
		started, err := Hold(context.Background(), nil, startedSpec)
		if err != nil {
			t.Errorf("starting: %v", err)
			return
		}
		started.Release()
		next, err := Attach(context.Background(), startedSpec.Socket)
		if err != nil {
			t.Errorf("taking on: %v", err)
			return
		}
		next.Kill()
		next.Forget()
	})
	loose()
	if n := late.Load(); n != maxAside || Stuck(spec.Socket) {
		t.Fatalf("%d connected late, still stuck %v", n, Stuck(spec.Socket))
	}
	endsOn(t, h, spec)
}

// One that connects once it was given up on is hung up without a word: the
// holder takes the latest to connect for its Node.
func TestALateConnectionIsNotGreeted(t *testing.T) {
	h, spec := wedgedHolder(t)
	h.Release()
	loose := stick(t, "connecting")
	ask := askPeer
	var asked atomic.Bool
	askPeer = func(c net.Conn) int {
		asked.Store(true)
		return ask(c)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := Attach(ctx, spec.Socket); err == nil {
		t.Fatal("attached")
	}
	loose()
	if asked.Load() {
		t.Fatal("went on once connected")
	}
}

// Whatever stands still, ending what is on a socket is given up on in
// bounded time, and works once it is tried again.
func TestEndingIsBoundedWhateverStandsStill(t *testing.T) {
	for _, step := range []string{"connecting", "asking who serves it", "hanging up"} {
		t.Run(step, func(t *testing.T) {
			h, spec := wedgedHolder(t)
			loose := stick(t, step)
			bounded(t, "letting go", h.Release)
			bounded(t, "attaching", func() {
				ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
				defer cancel()
				if _, err := Attach(ctx, spec.Socket); err == nil {
					t.Error("attached")
				}
			})
			bounded(t, "ending", func() {
				err := ForceSocket(context.Background(), spec.Socket)
				if step == "hanging up" {
					// By then it is known what to end.
					if err != nil {
						t.Error(err)
					}
				} else if err == nil || !h.agent.running() || !h.holder.running() {
					t.Errorf("said %v, with the agent running %v and its holder %v", err, h.agent.running(), h.holder.running())
				}
			})
			loose()
			bounded(t, "ending again", func() {
				if err := ForceSocket(context.Background(), spec.Socket); err != nil {
					t.Error(err)
				}
			})
			if h.agent.running() || h.holder.running() {
				t.Fatal("something still runs")
			}
			notHeld(t, spec)
		})
	}
}

// The same for what this Node is attached to.
func TestForceIsBoundedThoughHangingUpStandsStill(t *testing.T) {
	h, spec := wedgedHolder(t)
	loose := stick(t, "hanging up")
	bounded(t, "ending", func() {
		if err := h.Force(); err != nil {
			t.Error(err)
		}
		h.Forget()
	})
	loose()
	if h.agent.running() || h.holder.running() {
		t.Fatal("something still runs")
	}
	notHeld(t, spec)
}
