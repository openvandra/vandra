//go:build !windows

package claude

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// stubHolder serves a session's socket as a holder does, by hand, so that
// what it says and when can be chosen: its hello, and when it sends the
// output it kept.
type stubHolder struct {
	t      *testing.T
	conn   chan net.Conn
	writes chan []byte
	ended  chan byte
}

// wokenOutput is what a Claude Code writes as it begins and ends a turn
// on its own, as on news that a background task ended.
var wokenOutput = strings.Join([]string{
	`{"type":"system","subtype":"init","session_id":"s"}`,
	`{"type":"assistant","message":{"id":"msg_news","role":"assistant","content":[{"type":"text","text":"You said: news"}]}}`,
	`{"type":"result","subtype":"success","is_error":false,"result":"You said: news"}`,
}, "\n") + "\n"

// serveStub holds h's session as a holder that greets with hello, given
// as JSON without the tag, which it adds.
func serveStub(t *testing.T, h *harness, hello map[string]any) *stubHolder {
	t.Helper()
	socket, err := h.agent.socket(sid)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	// A process for the pid it names, apart from the test's own group.
	sleep := exec.Command("sleep", "60")
	sleep.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := sleep.Start(); err != nil {
		t.Fatal(err)
	}
	tag, _ := json.Marshal(kept{Environment: environmentFor(h.ref.Provider).digest, Mode: "default", Session: sid, Resting: true, ToolsKey: toolsKey(nil), Installed: h.agent.Installed()})
	hello["v"], hello["pid"], hello["in"], hello["tag"] = 1, sleep.Process.Pid, 0, json.RawMessage(tag)
	greeting, _ := json.Marshal(hello)
	s := &stubHolder{t: t, conn: make(chan net.Conn, 1), writes: make(chan []byte, 64), ended: make(chan byte, 8)}
	go func() {
		c, err := ln.Accept()
		_ = ln.Close()
		if err != nil {
			return
		}
		_ = stubFrame(c, 'h', greeting)
		s.conn <- c
		for {
			var head [5]byte
			if _, err := io.ReadFull(c, head[:]); err != nil {
				return
			}
			b := make([]byte, binary.BigEndian.Uint32(head[1:]))
			if _, err := io.ReadFull(c, b); err != nil {
				return
			}
			switch head[0] {
			case 'w':
				s.writes <- b
			case 'c', 't', 'k', 'q':
				s.ended <- head[0]
				_ = c.Close()
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		_ = sleep.Process.Kill()
		_ = sleep.Wait()
	})
	return s
}

func stubFrame(w io.Writer, kind byte, b []byte) error {
	head := [5]byte{kind}
	binary.BigEndian.PutUint32(head[1:], uint32(len(b)))
	_, err := w.Write(append(head[:], b...))
	return err
}

// replay sends the output kept since the mark, once a Node has attached.
func (s *stubHolder) replay() {
	s.t.Helper()
	select {
	case c := <-s.conn:
		s.conn <- c
		if err := stubFrame(c, 'o', []byte(wokenOutput)); err != nil {
			s.t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		s.t.Fatal("no Node attached")
	}
}

// quiet says nothing was written to the agent for a while.
func (s *stubHolder) quiet(why string) {
	s.t.Helper()
	select {
	case b := <-s.writes:
		s.t.Fatalf("%s: wrote %s", why, b)
	case <-time.After(200 * time.Millisecond):
	}
}

// A process whose holder replays the turn it began while no Node was
// there is given to a user's turn only once the replay has been read,
// whether the Node took it on as it started or the turn found it: the
// user's turn then does not end with that turn's result.
func TestAUserTurnWaitsForTheReplayToBeRead(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	for _, adopted := range []bool{true, false} {
		t.Run(map[bool]string{true: "adopted", false: "taken by the turn"}[adopted], func(t *testing.T) {
			h := heldHarness(t)
			h.agent.PruneAround(known(true))
			stub := serveStub(t, h, map[string]any{"out": len(wokenOutput)})
			if adopted {
				h.agent.Woken(func(string) {})
			}
			c, cancel := context.WithCancel(ctx(t))
			defer cancel()
			done := h.turnOn(c, sid, "hello")
			if !adopted {
				// The turn attaches to the holder itself.
				c := <-stub.conn
				stub.conn <- c
			}
			stub.quiet("before the replay was read")
			stub.replay()
			select {
			case <-stub.writes:
			case err := <-done:
				t.Fatalf("ended with %v before giving its prompt", err)
			case <-time.After(5 * time.Second):
				t.Fatal("never went on once the replay was read")
			}
			select {
			case err := <-done:
				t.Fatalf("ended with the replayed turn's result: %v", err)
			case <-time.After(200 * time.Millisecond):
			}
		})
	}
}

// A turn given up while it waits for the replay neither goes on nor ends
// the process it would have taken.
func TestAUserTurnGivenUpWhileTheReplayIsReadLeavesTheProcess(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	stub := serveStub(t, h, map[string]any{"out": len(wokenOutput)})
	c, cancel := context.WithTimeout(ctx(t), 300*time.Millisecond)
	defer cancel()
	if err := <-h.turnOn(c, sid, "hello"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ended with %v", err)
	}
	stub.quiet("given up")
	select {
	case k := <-stub.ended:
		t.Fatalf("ended the process (%c)", k)
	default:
	}
}

// A holder of an earlier version does not say how much it replays: its
// process is never given to a user's turn on the strength of having read
// nothing yet, however late what it kept arrives, though the turn it
// began is still told of.
func TestAProcessFromAnEarlierHolderIsNotGivenToAUserTurn(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	stub := serveStub(t, h, map[string]any{})
	woke := make(chan string, 8)
	h.agent.Woken(func(id string) { woke <- id })
	c, cancel := context.WithTimeout(ctx(t), time.Second)
	defer cancel()
	done := h.turnOn(c, sid, "hello")
	stub.quiet("before anything was replayed")
	stub.replay()
	awaitWoke(t, woke)
	if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ended with %v", err)
	}
	stub.quiet("on an earlier holder's process")
	if !h.agent.Awake(h.ref) {
		t.Fatal("the turn it began is not there to follow")
	}
}

// A turn waits only so long for the replay of a process it cannot know
// it has read, as an earlier holder's: past the bound it runs on that
// process, as the session's one writer, rather than waiting on or
// starting another beside it, and the process's work goes on.
func TestATurnRunsOnAnEarlierHoldersProcessPastTheBound(t *testing.T) {
	defer func(d time.Duration) { replayWait = d }(replayWait)
	replayWait = 300 * time.Millisecond
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	stub := serveStub(t, h, map[string]any{})
	h.agent.Woken(func(string) {})
	stub.replay()
	began := time.Now()
	done := h.turnOn(ctx(t), sid, "hello")
	select {
	case b := <-stub.writes:
		if time.Since(began) < replayWait {
			t.Fatalf("given to the turn before the bound: wrote %s", b)
		}
	case err := <-done:
		t.Fatalf("ended with %v without giving its prompt", err)
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting past the bound")
	}
	if n := h.launches(); n != 0 {
		t.Fatalf("started %d beside it", n)
	}
	select {
	case k := <-stub.ended:
		t.Fatalf("ended it (%c)", k)
	default:
	}
}

// A holder that said what it replays and does not send it all holds up a
// turn only so long: the turn fails with a reason to send again, and the
// process is kept.
func TestAReplayThatDoesNotCompleteFailsTheTurnAndKeepsTheProcess(t *testing.T) {
	defer func(d time.Duration) { replayWait = d }(replayWait)
	replayWait = 300 * time.Millisecond
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	stub := serveStub(t, h, map[string]any{"out": len(wokenOutput)})
	h.agent.Woken(func(string) {})
	if err := <-h.turnOn(ctx(t), sid, "hello"); !errors.Is(err, errReplayPending) {
		t.Fatalf("ended with %v", err)
	}
	stub.quiet("before the replay was read")
	select {
	case k := <-stub.ended:
		t.Fatalf("ended the process (%c)", k)
	default:
	}
	// Stop does not wait for replay to catch up, and a replacement can
	// start without reading the missing bytes from the old process.
	stopped := make(chan error, 1)
	go func() { stopped <- h.agent.StopSession(ctx(t), h.ref) }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop waited for the missing replay")
	}
	other := h.ref
	other.Model = "another"
	if err := h.agent.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d replacements", n)
	}
}
