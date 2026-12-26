package claude

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// A permission request or an unfollowed turn can keep inherited work from
// settling indefinitely. Explicit stop must not wait for either to finish.
func TestStopEndsInheritedWorkBeforeChangingModels(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	for _, state := range []string{"permission", "outstanding", "awake"} {
		t.Run(state, func(t *testing.T) {
			h := heldHarness(t)
			if state == "awake" {
				h.agent.PruneAround(known(true))
				if _, err := h.turn(ctx(t), "wake"); err != nil {
					t.Fatal(err)
				}
				h.agent.Detach()
			} else {
				h.detachDuring("tool", h.askedYet)
			}
			next := h.nextNode()
			next.PruneAround(known(false))
			woke := make(chan string, 8)
			next.Woken(func(id string) { woke <- id })
			if state != "awake" {
				other := h.ref
				other.Model = "another"
				if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errTurnRunning) {
					t.Fatalf("with another model: %v", err)
				}
			}
			awaitWoke(t, woke)
			if state == "outstanding" {
				if err := next.FollowWoken(ctx(t), h.ref, failingOutput{&recorder{h: h}}); err == nil {
					t.Fatal("followed despite failing output")
				}
				next.mu.Lock()
				outstanding := next.procs[sid].proc.isOutstanding()
				next.mu.Unlock()
				if !outstanding {
					t.Fatal("turn was not left outstanding")
				}
			} else if !next.Awake(h.ref) {
				t.Fatal("no inherited work waiting to be followed")
			}
			stopped := make(chan error, 1)
			go func() { stopped <- next.StopSession(ctx(t), h.ref) }()
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("stop waited for inherited work to finish")
			}
			if h.held() {
				t.Fatal("stopped process still held")
			}
			other := h.ref
			other.Model = "another"
			if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); err != nil {
				t.Fatal(err)
			}
			if n := h.launches(); n != 2 {
				t.Fatalf("launched %d times", n)
			}
		})
	}
}

// A stopped session's Claude Code ends; started again it resumes the same
// conversation, and the next turn takes that process rather than another.
func TestAStoppedSessionStartsAgainOnItsConversation(t *testing.T) {
	h := heldHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = native(h.ref)
	if err := h.agent.StopSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if running, _ := h.agent.Processes(ctx(t)); len(running) != 0 {
		t.Fatalf("still running %v", running)
	}
	if err := h.agent.StartSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if running, _ := h.agent.Processes(ctx(t)); len(running) != 1 {
		t.Fatalf("running %v", running)
	}
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}
	var launches []string
	for _, l := range h.logLines() {
		if strings.Contains(l, "--input-format") {
			launches = append(launches, l)
		}
	}
	if len(launches) != 2 || !strings.Contains(launches[1], "--resume="+h.ref.Native) {
		t.Fatalf("launches %q", launches)
	}
	if n := len(h.transcript()); n != 6 {
		t.Fatalf("transcript has %d items", n)
	}
}
