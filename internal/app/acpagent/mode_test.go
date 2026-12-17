package acpagent

import (
	"context"
	"errors"
	"io"
	"path/filepath"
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

// An agent that keeps asking by the mode its turn began in, as Antigravity
// does, has its edits allowed once a level that edits without asking is
// chosen mid-turn; its commands are still asked of the person.
func TestALevelChosenMidTurnAllowsWhatItAllows(t *testing.T) {
	a := &Agent{Levels: []*apppb.PermissionLevel{
		{Id: "ask", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK},
		{Id: "edits", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
	}}
	out := &output{asked: make(chan *apppb.Request, 4), answer: func(*apppb.Request) app.Answer { return app.Answer{Option: "deny"} }}
	r := newRecorder(a, io.Discard, out)
	ask := func(kind string) string {
		t.Helper()
		o, err := r.permit(ctx(t), acp.RequestPermissionRequest{ToolCall: acp.SessionUpdate{ToolCallID: "c", Kind: &kind},
			Options: []acp.PermissionOption{{OptionID: "allow", Kind: acp.AllowOnce}, {OptionID: "deny", Kind: acp.RejectOnce}}})
		if err != nil {
			t.Fatal(err)
		}
		return o.OptionID
	}
	if got := ask("edit"); got != "deny" || len(out.asked) != 1 {
		t.Fatalf("before a level was chosen: %q, asked %d", got, len(out.asked))
	}
	r.setLevel("edits")
	if got := ask("edit"); got != "allow" || len(out.asked) != 1 {
		t.Fatalf("an edit after edits was chosen: %q, asked %d", got, len(out.asked))
	}
	if got := ask("execute"); got != "deny" || len(out.asked) != 2 {
		t.Fatalf("a command after edits was chosen: %q, asked %d", got, len(out.asked))
	}
	r.setLevel("ask")
	if got := ask("edit"); got != "deny" || len(out.asked) != 3 {
		t.Fatalf("an edit after ask was chosen again: %q, asked %d", got, len(out.asked))
	}
}

// A model that offers its levels under an option ID of its own is set to
// a level by that ID, not the one the session's first model used.
func TestALevelIsSetByTheChosenModelsOwnOption(t *testing.T) {
	a := fake(t, fakeacp.Options{
		Models:         []string{"fast", "planner"},
		ModelEffortIDs: map[string]string{"planner": "planner_reasoning"},
		ModelEfforts:   map[string][]string{"planner": {"low", "medium", "high"}},
	})
	a.ModelOption, a.EffortOption = "model", "thought_level"
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "planner", Effort: "medium"}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hi"}, out); err != nil {
		t.Fatal(err)
	}
	if id, cur := a.cur.Load().open.optionID(out.bound, "thought_level"); id != "planner_reasoning" || cur != "medium" {
		t.Fatalf("effort option %q at %q", id, cur)
	}
}

// A session choosing no model after another is returned to the model a
// new session starts on, and a level is set for that one.
func TestChoosingNoModelReturnsToTheDefault(t *testing.T) {
	a := fake(t, fakeacp.Options{
		Models:       []string{"fast", "planner"},
		ModelEfforts: map[string][]string{"fast": {"low", "medium"}, "planner": {}},
	})
	a.ModelOption, a.EffortOption = "model", "thought_level"
	kept := NewKeptModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level")
	a.Setup, a.DefaultModel = kept.Keep, kept.DefaultModel
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "planner"}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
		t.Fatal(err)
	}
	s.Native, s.Model, s.Effort = out.bound, "", "medium"
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
		t.Fatal(err)
	}
	open := a.cur.Load().open
	if _, model := open.optionID(s.Native, "model"); model != "fast" {
		t.Errorf("model after choosing the default: %q", model)
	}
	if _, effort := open.optionID(s.Native, "thought_level"); effort != "medium" {
		t.Errorf("effort after choosing the default: %q", effort)
	}
}

// A session resumed by a program that has not yet seen a new session,
// as after agy is upgraded, may be on any model: choosing no model, it is
// returned to the one a new session says is the default, or, where none
// says, the turn ends before any prompt is sent.
func TestAResumedSessionChoosingNoModelRunsNoOtherModel(t *testing.T) {
	for _, learns := range []bool{true, false} {
		o := fakeacp.Options{Dir: t.TempDir(), Modes: []string{"default"}, Models: []string{"fast", "planner"}}
		first := fake(t, o)
		first.ModelOption = "model"
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "planner"}
		out := &output{}
		if err := first.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
			t.Fatal(err)
		}
		first.Close()

		a := fake(t, o)
		a.ModelOption = "model"
		kept := NewKeptModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level")
		a.Setup, a.DefaultModel = kept.Keep, kept.DefaultModel
		if !learns {
			a.Setup = func(acp.SessionSetup, bool) {}
		}
		s.Native = out.bound
		// Chosen again, planner is not set, the session being on it.
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
			t.Fatal(err)
		}
		s.Model = ""
		err := a.Turn(ctx(t), s, app.Prompt{Text: "three"}, &output{})
		got := summary(items(t, a, s))
		if !learns {
			if err == nil || !strings.Contains(err.Error(), "default") {
				t.Errorf("no default known: %v", err)
			}
			if strings.Contains(got, "three") {
				t.Errorf("prompt sent with no default known: %s", got)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		// The reply names the model the prompt ran on.
		if _, ran, _ := strings.Cut(got, "Heard: three ["); !strings.HasPrefix(ran, " fast]") {
			t.Errorf("transcript %s", got)
		}
	}
}

// A session offering no choice of model is not asked to run the default
// a session before said.
func TestASessionOfferingNoModelIsNotMovedToTheDefault(t *testing.T) {
	a := fake(t, fakeacp.Options{})
	a.ModelOption = "model"
	a.DefaultModel = func() string { return "fast" }
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir()}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hi"}, &output{}); err != nil {
		t.Fatal(err)
	}
}

// A model the agent takes but does not run ends the turn: no level is
// set, nor prompt sent, for another model.
func TestATurnStopsWhenTheAgentRunsAnotherModel(t *testing.T) {
	a := fake(t, fakeacp.Options{Models: []string{"fast", "planner"}, IgnoreModel: "planner"})
	a.ModelOption, a.EffortOption = "model", "thought_level"
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "planner", Effort: "low"}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hi"}, &output{}); err == nil || !strings.Contains(err.Error(), "planner") {
		t.Fatalf("turn on the wrong model: %v", err)
	}
}

func TestFallbackEchoDoesNotChangeTheRequestedLevel(t *testing.T) {
	opened := newOpenSessions()
	opened.add("s", acp.SessionSetup{Modes: &acp.SessionModeState{
		CurrentModeID: "default", AvailableModes: []acp.SessionMode{{ID: "default"}, {ID: "edit"}},
	}}, map[string]string{"auto": "edit"})
	if got := opened.targetMode("s", "auto"); got != "edit" {
		t.Fatalf("fallback %q", got)
	}
	if got := opened.reportedMode("s", "edit"); got != "auto" {
		t.Fatalf("echo lowered the requested level to %q", got)
	}
	if got := opened.reportedMode("s", "default"); got != "default" {
		t.Fatalf("agent's move was lost: %q", got)
	}
	if got := opened.reportedMode("s", "edit"); got != "edit" {
		t.Fatalf("stale fallback after agent's move: %q", got)
	}
}

func TestPersistentPermissionIsNeverOfferedAsAllowOnce(t *testing.T) {
	out := &output{asked: make(chan *apppb.Request, 1), answer: func(*apppb.Request) app.Answer { return app.Answer{Option: "once"} }}
	r := newRecorder(&Agent{}, io.Discard, out)
	res, err := r.permit(ctx(t), acp.RequestPermissionRequest{ToolCall: acp.SessionUpdate{ToolCallID: "c"},
		Options: []acp.PermissionOption{{OptionID: "always", Kind: acp.AllowAlways}, {OptionID: "once", Kind: acp.AllowOnce}}})
	if err != nil || res.OptionID != "once" {
		t.Fatalf("choice %+v, %v", res, err)
	}
	opts := (<-out.asked).GetPermission().GetOptions()
	if len(opts) != 2 || opts[0].GetKind() == apppb.OptionKind_OPTION_KIND_ALLOW_ONCE || opts[1].GetKind() != apppb.OptionKind_OPTION_KIND_ALLOW_ONCE {
		t.Fatalf("options %v", opts)
	}
}
