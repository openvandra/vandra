//go:build darwin || linux

package claude

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// wedge stops the holder of agent, a process of its own, where it is, and
// gives its process id.
func wedge(t *testing.T, agent int) int {
	t.Helper()
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(agent)).Output()
	if err != nil {
		t.Fatal(err)
	}
	holder, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || holder <= 1 || holder == os.Getpid() {
		t.Fatalf("holder %q", out)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-agent, syscall.SIGKILL)
		_ = syscall.Kill(holder, syscall.SIGKILL)
	})
	if err := syscall.Kill(holder, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	return holder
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
			stopped := make(chan error, 1)
			go func() { stopped <- h.agent.StopSession(context.Background(), h.ref) }()
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("still stopping")
			}
			h.gone(pid)
			if _, err := h.turn(ctx(t), "again"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
