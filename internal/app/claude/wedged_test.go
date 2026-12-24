//go:build darwin || linux || windows

package claude

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// wedge stops the holder of agent, a process of its own, where it is, and
// gives its process id.
func wedge(t *testing.T, agent int) int {
	t.Helper()
	holder := parentOf(t, agent)
	if holder <= 1 || holder == os.Getpid() {
		t.Fatalf("holder %d", holder)
	}
	t.Cleanup(func() {
		end(agent)
		end(holder)
	})
	freeze(t, holder)
	return holder
}

// stops has h's session stopped within half a minute, or tells where
// everything is.
func (h *harness) stops() {
	h.t.Helper()
	stopped := make(chan error, 1)
	go func() { stopped <- h.agent.StopSession(context.Background(), h.ref) }()
	select {
	case err := <-stopped:
		if err != nil {
			h.t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		all := make([]byte, 1<<20)
		h.t.Fatalf("still stopping after 30 s:\n%s", all[:runtime.Stack(all, true)])
	}
}

// Stopping a session ends its Claude Code in bounded time though the holder
// does nothing it is told, whether this Node or an earlier one started it,
// and leaves the session free for its next turn.
func TestStopEndsAClaudeCodeWhoseHolderIsWedged(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		t.Run("of an earlier Node "+strconv.FormatBool(earlier), func(t *testing.T) {
			defer func(d time.Duration) { leftoverTimeout = d }(leftoverTimeout)
			leftoverTimeout = time.Second
			h := heldHarness(t)
			h.agent.Holder = []string{os.Args[0], "agent-hold"}
			h.agent.PruneAround(known(true))
			if _, err := h.turn(ctx(t), "hello"); err != nil {
				t.Fatal(err)
			}
			pid := h.running(sid).h.Pid
			if earlier {
				h.agent.Detach()
				next := h.nextNode()
				next.Holder = h.agent.Holder
				h.agent = next
			}
			wedge(t, pid)
			h.stops()
			h.gone(pid)
			if _, err := h.turn(ctx(t), "again"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
