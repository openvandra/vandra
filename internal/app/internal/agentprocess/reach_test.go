//go:build darwin || linux || windows

package agentprocess

import (
	"context"
	"net"
	"runtime"
	"sync"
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
			return len(open) + len(asides)
		}
		for end := time.Now().Add(10 * time.Second); left() > 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Errorf("%d connections and %d steps are left", len(open), len(asides))
				break
			}
		}
		dialSocket, askPeer, hangUp = dial, ask, hang
	})
	t.Cleanup(loose)
	return loose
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
