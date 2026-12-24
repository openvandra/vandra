//go:build darwin || linux || windows

package claude

import (
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A session a turn took on while the Node was still going through what an
// earlier one left keeps its connection, its process and what it has
// scheduled: listing it as not taken on would connect to its holder, which
// drops this Node's own connection for that.
func TestASessionTakenOnMeanwhileKeepsItsWakeup(t *testing.T) {
	for name, scan := range map[string]func(t *testing.T, h *harness, pid int, turn func()){
		// Another holder, looked at first, does not answer until then.
		"before it is looked at": func(t *testing.T, h *harness, _ int, turn func()) {
			ln, err := net.Listen("unix", filepath.Join(h.agent.Holds, "0000000000000000"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ln.Close() }()
			scanned := make(chan struct{})
			go func() {
				defer close(scanned)
				h.agent.Woken(func(string) {})
			}()
			slow, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			turn()
			_ = slow.Close()
			_ = ln.Close()
			<-scanned
		},
		// Its own did not answer, and does again.
		"as it is being listed": func(t *testing.T, h *harness, pid int, turn func()) {
			holder := wedge(t, pid)
			own, err := h.agent.socket(sid)
			if err != nil {
				t.Fatal(err)
			}
			var once sync.Once
			done := make(chan struct{})
			listing := func(socket string) {
				if socket != own {
					return
				}
				once.Do(func() {
					thaw(t, holder)
					go func() {
						defer close(done)
						turn()
					}()
					// It is to wait for the listing, which goes on then.
					select {
					case <-done:
					case <-time.After(time.Second):
					}
				})
			}
			beforeListing.Store(&listing)
			defer beforeListing.Store(nil)
			h.agent.Woken(func(string) {})
			<-done
		},
	} {
		t.Run(name, func(t *testing.T) {
			retireAt(t, 5*time.Millisecond, 0)
			straysAt(t, time.Hour, 0)
			h := heldHarness(t)
			h.agent.Holder = []string{os.Args[0], "agent-hold"}
			h.agent.PruneAround(known(true))
			if _, err := h.turn(ctx(t), "cron"); err != nil {
				t.Fatal(err)
			}
			h.ref.Native = native(h.ref)
			pid := h.running(sid).h.Pid
			h.agent.Detach()
			next := h.nextNode()
			next.Holder = h.agent.Holder
			next.PruneAround(known(true))
			h.agent = next
			scan(t, h, pid, func() {
				if _, err := h.turn(ctx(t), "hello"); err != nil {
					t.Error(err)
				}
			})
			// A holder lets go of the one before only after a second, and
			// one whose connection is gone is ended a moment later.
			time.Sleep(2 * time.Second)
			if p := h.running(sid); p == nil || !p.alive() || p.h.Pid != pid {
				t.Fatal("its connection was taken away, or its process ended")
			}
			if !h.listed(sid) || h.wakes() == "" {
				t.Fatal("not listed with its wakeup")
			}
			if n := h.launches(); n != 1 {
				t.Fatalf("launched %d times", n)
			}
		})
	}
}
