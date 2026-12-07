package acpagent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/acp"
	"github.com/Bowl42/vandra/internal/app/internal/fakeacp"
	"github.com/Bowl42/vandra/internal/apppb"
)

// A mode the agent moves to by itself, between turns, is not taken for
// the one last set: the next turn's level is put in force again.
func TestALevelIsSetAgainAfterTheAgentMovesMode(t *testing.T) {
	a := fake(t, fakeacp.Options{Modes: []string{"plan", "edit"}})
	a.Levels = []*apppb.PermissionLevel{{Id: "plan"}, {Id: "edit"}}
	a.Modes = map[string]string{"plan": "plan", "edit": "edit"}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Permission: "plan"}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
		t.Fatal(err)
	}
	s.Native = out.bound

	// The agent moves to edit and says so, outside any turn.
	p, err := a.Process(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetMode(ctx(t), s.Native, "edit"); err != nil {
		t.Fatal(err)
	}
	a.Update(acp.SessionNotification{SessionID: s.Native, Update: acp.SessionUpdate{SessionUpdate: acp.UpdateMode, CurrentModeID: "edit"}})

	if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if got := summary(items(t, a, s)); !strings.HasSuffix(got, "agent:Heard: two [plan ] | usage") {
		t.Fatalf("transcript %s", got)
	}
}

// A config option whose ID differs from its category (such as id "thinking"
// with category "thought_level") is resolved by category when setting it.
func TestConfigOptionResolvesByCategory(t *testing.T) {
	a := fake(t, fakeacp.Options{
		Models:   []string{"claude-sonnet"},
		EffortID: "thinking",
	})
	a.ModelOption = "model"
	a.EffortOption = "thought_level"
	out := &output{}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Effort: "low"}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hi"}, out); err != nil {
		t.Fatal(err)
	}
	s.Native = out.bound
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "again"}, &output{}); err != nil {
		t.Fatal(err)
	}
}

// A level chosen while a turn runs is put in force in that turn, not left
// for the next, so the agent stops asking what the new level allows.
func TestALevelChosenMidTurnTakesEffectAtOnce(t *testing.T) {
	a := fake(t, fakeacp.Options{Modes: []string{"plan", "edit"}})
	a.Levels = []*apppb.PermissionLevel{{Id: "plan"}, {Id: "edit"}}
	a.Modes = map[string]string{"plan": "plan", "edit": "edit"}
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Permission: "plan"}
	out := &output{}
	turn, stop := context.WithCancel(ctx(t))
	done := make(chan error, 1)
	go func() { done <- a.Turn(turn, s, app.Prompt{Text: "wait"}, out) }()
	for !strings.Contains(summary(liveOf(out)), "Working") {
		time.Sleep(10 * time.Millisecond)
	}
	s.Native, s.Permission = out.bound, "edit"
	if err := a.SetPermission(ctx(t), s); err != nil {
		t.Fatal(err)
	}
	if got := a.cur.Load().open.mode(s.Native); got != "edit" {
		t.Fatalf("mode %q mid-turn", got)
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped with %v", err)
	}
	if err := a.SetPermission(ctx(t), s); !errors.Is(err, errNoTurn) {
		t.Fatalf("set with no turn running: %v", err)
	}
}
