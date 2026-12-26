package codex

import (
	"encoding/json"
	"errors"
	"github.com/openvandra/vandra/internal/app"
	"testing"
)

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestTurnRunsAtTheSessionsLevel(t *testing.T) {
	a, s := newServer(t)
	full := session
	full.Permission = "full"
	r := &recorder{}
	if err := a.Turn(ctx(t), full, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	th, tu := s.threads[0], s.turns[0]
	if th["sandbox"] != "danger-full-access" || th["approvalPolicy"] != "never" ||
		tu["approvalPolicy"] != "never" || jsonOf(tu["sandboxPolicy"]) != `{"type":"dangerFullAccess"}` {
		t.Fatalf("thread %v, turn %v", th, tu)
	}
	if r.applied != 1 {
		t.Fatalf("applied %d", r.applied)
	}
}

// A changed level reaches a thread already loaded with the next turn.
func TestLevelChangeTakesTheNextTurn(t *testing.T) {
	a, s := newServer(t)
	bound := session
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	bound.Native, bound.Permission = "thr-1", "read-only"
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if len(s.threads) != 1 || jsonOf(s.turns[1]["sandboxPolicy"]) != `{"networkAccess":false,"type":"readOnly"}` {
		t.Fatalf("threads %v, turns %v", s.threads, s.turns)
	}
}

// Codex keeps a running thread's policy when it is resumed, so a resumed
// thread may report the level an earlier turn left; it must still be one of
// Vandra's, and the turn then sets the session's.
func TestResumedThreadMayHaveAnotherLevel(t *testing.T) {
	a, s := newServer(t)
	bound := session
	bound.Native = "thr-old"
	s.sandbox = map[string]any{"type": "readOnly", "networkAccess": false}
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if jsonOf(s.turns[0]["sandboxPolicy"]) != jsonOf(workspaceSandbox) {
		t.Fatalf("turn %v", s.turns[0])
	}
	a, s = newServer(t)
	s.sandbox = map[string]any{"type": "externalSandbox", "networkAccess": "enabled"}
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{}); !errors.Is(err, errPolicy) {
		t.Fatalf("unknown policy: %v", err)
	}
}
