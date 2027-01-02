package acpagent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
	"github.com/openvandra/vandra/internal/apppb"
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

// Clearing effort back to default ("") returns an open session to its
// model's default effort rather than keeping the previous turn's level.
func TestChoosingNoEffortReturnsToTheDefault(t *testing.T) {
	a := fake(t, fakeacp.Options{
		Models:       []string{"fast"},
		ModelEfforts: map[string][]string{"fast": {"low", "medium", "high"}},
	})
	a.ModelOption, a.EffortOption = "model", "thought_level"
	kept := NewKeptModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level")
	a.Setup, a.Config, a.DefaultModel, a.DefaultEffort, a.KeepDefaultEffort = kept.Keep, kept.KeepConfig, kept.DefaultModel, kept.DefaultEffort, kept.KeepDefaultEffort
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
		t.Fatal(err)
	}
	open := a.cur.Load().open
	if _, effort := open.optionID(out.bound, "thought_level"); effort != "low" {
		t.Fatalf("effort after first turn: %q", effort)
	}
	s.Native, s.Effort = out.bound, ""
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if _, effort := open.optionID(out.bound, "thought_level"); effort != "high" {
		t.Fatalf("effort after resetting to default: %q, want high", effort)
	}
}

// Switching models on a dirty session whose agent carries over effort must not
// overwrite the recorded default effort for either model.
func TestDirtyMultiModelEffortRoundTripRestoresDefault(t *testing.T) {
	a := fake(t, fakeacp.Options{
		Models: []string{"fast", "deep"},
		ModelEfforts: map[string][]string{
			"fast": {"low", "high"},
			"deep": {"low", "high"},
		},
	})
	a.ModelOption, a.EffortOption = "model", "thought_level"
	kept := NewKeptModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level")
	a.Setup, a.Config, a.DefaultModel, a.DefaultEffort, a.KeepDefaultEffort = kept.Keep, kept.KeepConfig, kept.DefaultModel, kept.DefaultEffort, kept.KeepDefaultEffort

	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
		t.Fatal(err)
	}
	s.Native = out.bound

	// Switch to deep while session effort is dirty ("low").
	s.Model, s.Effort = "deep", "low"
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
		t.Fatal(err)
	}

	// Returning to fast with empty effort must restore "high", not polluted "low".
	s.Model, s.Effort = "fast", ""
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "three"}, &output{}); err != nil {
		t.Fatal(err)
	}
	open := a.cur.Load().open
	if _, effort := open.optionID(out.bound, "thought_level"); effort != "high" {
		t.Fatalf("fast effort after dirty round-trip: %q, want high", effort)
	}

	// Clearing effort on deep probes clean default ("high") once and applies it.
	s.Model, s.Effort = "deep", ""
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "four"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if _, effort := open.optionID(out.bound, "thought_level"); effort != "high" {
		t.Fatalf("deep effort after clearing: %q, want high", effort)
	}
}

// Reopening a session after restart on a non-default model resets effort to
// that model's default via a single probe session and never repeats session/new.
func TestReopenedNonDefaultModelResetsEffortWithoutRepeatNewSession(t *testing.T) {
	dir := t.TempDir()
	opts := fakeacp.Options{
		Dir:    dir,
		Models: []string{"fast", "deep"},
		ModelEfforts: map[string][]string{
			"fast": {"low", "high"},
			"deep": {"low", "high"},
		},
	}
	cwd := t.TempDir()
	a1 := fake(t, opts)
	a1.ModelOption, a1.EffortOption = "model", "thought_level"
	kept1 := NewKeptModels(filepath.Join(t.TempDir(), "m1.json"), "model", "thought_level")
	a1.Setup, a1.Config, a1.DefaultModel, a1.DefaultEffort, a1.KeepDefaultEffort = kept1.Keep, kept1.KeepConfig, kept1.DefaultModel, kept1.DefaultEffort, kept1.KeepDefaultEffort

	out := &output{}
	s := app.SessionRef{ID: "v1", Cwd: cwd, Model: "deep", Effort: "low"}
	if err := a1.Turn(ctx(t), s, app.Prompt{Text: "before restart"}, out); err != nil {
		t.Fatal(err)
	}
	a1.Close()

	// Fresh process reopens session on non-default model "deep" with empty effort.
	a2 := fake(t, opts)
	a2.ModelOption, a2.EffortOption = "model", "thought_level"
	kept2 := NewKeptModels(filepath.Join(t.TempDir(), "m2.json"), "model", "thought_level")
	a2.Setup, a2.Config, a2.DefaultModel, a2.DefaultEffort, a2.KeepDefaultEffort = kept2.Keep, kept2.KeepConfig, kept2.DefaultModel, kept2.DefaultEffort, kept2.KeepDefaultEffort

	s.Native, s.Effort = out.bound, ""
	if err := a2.Turn(ctx(t), s, app.Prompt{Text: "after restart 1"}, &output{}); err != nil {
		t.Fatal(err)
	}
	open := a2.cur.Load().open
	if _, effort := open.optionID(out.bound, "thought_level"); effort != "high" {
		t.Fatalf("reopened deep effort: %q, want high", effort)
	}
	list1, err := a2.History(ctx(t), 100)
	if err != nil {
		t.Fatal(err)
	}

	// Subsequent turn with empty effort must not open another probe session.
	if err := a2.Turn(ctx(t), s, app.Prompt{Text: "after restart 2"}, &output{}); err != nil {
		t.Fatal(err)
	}
	list2, err := a2.History(ctx(t), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(list2) != len(list1) {
		t.Fatalf("repeated session/new on subsequent turn: sessions %d -> %d", len(list1), len(list2))
	}
}

func TestDefaultEffortWaitsForSessionOption(t *testing.T) {
	for _, id := range []string{"thought_level", "thinking"} {
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			a := fake(t, fakeacp.Options{Dir: dir, Models: []string{"fast"}, EffortID: id})
			a.ModelOption, a.EffortOption = "model", "thought_level"
			s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
			out := &output{}
			if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
				t.Fatal(err)
			}
			s.Native, s.Effort = out.bound, ""
			model := acp.ConfigOption{ID: "model", CurrentValue: []byte(`"fast"`), Options: acp.ConfigValues{{Value: "fast"}}}
			update := func(opts ...acp.ConfigOption) {
				a.Update(acp.SessionNotification{SessionID: s.Native, Update: acp.SessionUpdate{
					SessionUpdate: acp.UpdateConfig, ConfigOptions: opts,
				}})
			}
			// The default is still high, but the session no longer offers a selector.
			update(model)
			for i, text := range []string{"continue", "clear"} {
				s.ResetEffort = text == "clear"
				result := &resetOutput{}
				if err := a.Turn(ctx(t), s, app.Prompt{Text: text}, result); err != nil || result.confirmed {
					t.Fatalf("%s without option: confirmed=%v err=%v", text, result.confirmed, err)
				}
				if _, effort, n := readFakeSession(t, dir, s.Native); effort != "low" || n != i+2 {
					t.Fatalf("%s without option: effort=%q turns=%d", text, effort, n)
				}
			}
			update(model, acp.ConfigOption{ID: id, Category: "thought_level", CurrentValue: []byte(`"low"`)})
			result := &resetOutput{}
			if err := a.Turn(ctx(t), s, app.Prompt{Text: "later"}, result); err != nil || !result.confirmed {
				t.Fatalf("reset when option returned: confirmed=%v err=%v", result.confirmed, err)
			}
			if _, effort, n := readFakeSession(t, dir, s.Native); effort != "high" || n != 4 {
				t.Fatalf("after reset: effort=%q turns=%d", effort, n)
			}
		})
	}
}

// If the agent ignores an effort reset request, the turn fails explicitly.
func TestEffortResetVerifiesReceipt(t *testing.T) {
	a := fake(t, fakeacp.Options{
		Models:       []string{"fast"},
		ModelEfforts: map[string][]string{"fast": {"low", "high"}},
		IgnoreEffort: "high",
	})
	a.ModelOption, a.EffortOption = "model", "thought_level"
	kept := NewKeptModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level")
	a.Setup, a.Config, a.DefaultModel, a.DefaultEffort, a.KeepDefaultEffort = kept.Keep, kept.KeepConfig, kept.DefaultModel, kept.DefaultEffort, kept.KeepDefaultEffort

	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
	out := &output{}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
		t.Fatal(err)
	}
	s.Native, s.Effort = out.bound, ""
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err == nil || !strings.Contains(err.Error(), "effort") {
		t.Fatalf("expected explicit error on ignored effort reset, got %v", err)
	}
}

// If the agent's set_config_option reply omits the effort option, both setting
// and resetting effort fail before sending a prompt.
func TestEffortSetMissingOptionFailsWithoutPrompt(t *testing.T) {
	a := fake(t, fakeacp.Options{
		Models:          []string{"fast"},
		ModelEfforts:    map[string][]string{"fast": {"low", "high"}},
		OmitEffortOnSet: true,
	})
	a.ModelOption, a.EffortOption = "model", "thought_level"
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
	out := &output{}
	err := a.Turn(ctx(t), s, app.Prompt{Text: "must-not-send"}, out)
	if err == nil || !strings.Contains(err.Error(), "effort") {
		t.Fatalf("expected error when effort option is omitted from reply, got %v", err)
	}
	if _, statErr := os.Stat(a.transcriptPath(out.bound)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no transcript/prompt written after missing effort receipt, stat err=%v", statErr)
	}
	open := a.cur.Load().open
	if _, cur := open.optionID(out.bound, "thought_level"); cur != "" || !open.offers(out.bound, "thought_level") {
		t.Fatalf("failed effort write should invalidate only the cached value, got %q", cur)
	}
}

// learnDefaultEffort refuses to cache defaults when the probe reply omits or
// mismatches the target model, and only writes a negative cache entry once the
// target model is confirmed with no effort option.
func TestLearnDefaultEffortRequiresConfirmedModel(t *testing.T) {
	t.Run("missing model option", func(t *testing.T) {
		a := fake(t, fakeacp.Options{
			Models:         []string{"fast", "deep"},
			OmitModelOnSet: true,
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		p, err := a.process(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.learnDefaultEffort(ctx(t), p, t.TempDir(), "deep"); err == nil {
			t.Fatalf("expected error when probe reply omits model option")
		}
		if _, known := a.defaultEffortFor("deep"); known {
			t.Fatalf("cache polluted for deep after missing model option")
		}
	})

	t.Run("mismatched model option", func(t *testing.T) {
		a := fake(t, fakeacp.Options{
			Models:      []string{"fast", "deep"},
			IgnoreModel: "deep",
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		p, err := a.process(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.learnDefaultEffort(ctx(t), p, t.TempDir(), "deep"); err == nil {
			t.Fatalf("expected error when probe reply stays on fast")
		}
		if _, known := a.defaultEffortFor("deep"); known {
			t.Fatalf("cache polluted for deep after mismatched model")
		}
	})

	t.Run("confirmed model without effort hits negative cache", func(t *testing.T) {
		a := fake(t, fakeacp.Options{
			Models: []string{"fast", "deep"},
			ModelEfforts: map[string][]string{
				"fast": {"low", "high"},
				"deep": {},
			},
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		p, err := a.process(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		def, err := a.learnDefaultEffort(ctx(t), p, t.TempDir(), "deep")
		if err != nil {
			t.Fatal(err)
		}
		if def != "" {
			t.Fatalf("got default effort %q, want empty", def)
		}
		if got, known := a.defaultEffortFor("deep"); !known || got != "" {
			t.Fatalf("expected negative cache hit (empty, true), got (%q, %v)", got, known)
		}
		list1, err := a.History(ctx(t), 100)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.learnDefaultEffort(ctx(t), p, t.TempDir(), "deep"); err != nil {
			t.Fatal(err)
		}
		list2, err := a.History(ctx(t), 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(list2) != len(list1) {
			t.Fatalf("negative cache missed and created another probe session: %d -> %d", len(list1), len(list2))
		}
	})
}

// Canceling the caller context while a probe session is switching models must
// still send session/close for the probe session using an independent context.
func TestLearnDefaultEffortClosesProbeOnCancel(t *testing.T) {
	dir := t.TempDir()
	a := fake(t, fakeacp.Options{
		Dir:       dir,
		Models:    []string{"fast", "deep"},
		HangModel: "deep",
	})
	a.ModelOption, a.EffortOption = "model", "thought_level"
	p, err := a.process(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	probeCtx, cancelProbe := context.WithCancel(ctx(t))
	defer cancelProbe()
	done := make(chan error, 1)
	go func() {
		_, err := a.learnDefaultEffort(probeCtx, p, t.TempDir(), "deep")
		done <- err
	}()

	// History can expose the session before the caller receives its ID.
	var probeID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if id, err := os.ReadFile(filepath.Join(dir, "model.pending")); err == nil && len(id) > 0 {
			probeID = string(id)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if probeID == "" {
		t.Fatal("probe model switch did not start")
	}

	cancelProbe()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	closedPath := filepath.Join(dir, "closed.log")
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(closedPath); err == nil && strings.Contains(string(b), probeID) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("probe session %q was not closed after ctx cancellation", probeID)
}

func readFakeSession(t *testing.T, dir, id string) (model, effort string, turns int) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	var kept struct {
		Sessions map[string]struct {
			Model  string
			Effort string
			Turns  [][2]string
		}
	}
	if err := json.Unmarshal(b, &kept); err != nil {
		t.Fatal(err)
	}
	s, ok := kept.Sessions[id]
	if !ok {
		t.Fatalf("session %q not found in sessions.json", id)
	}
	return s.Model, s.Effort, len(s.Turns)
}

// If setting effort fails after the agent may have mutated server-side effort,
// subsequent turns must not short-circuit on the stale cached effort value.
func TestFailedEffortWriteRequiresFreshConfirmation(t *testing.T) {
	t.Run("explicit high recovers", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{
			Dir:            dir,
			Models:         []string{"fast"},
			ModelEfforts:   map[string][]string{"fast": {"low", "high"}},
			OmitEffortOnce: true,
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
		out := &output{}
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err == nil {
			t.Fatal("expected turn 1 to fail when effort option omitted")
		}
		if _, effort, turns := readFakeSession(t, dir, out.bound); effort != "low" || turns != 0 {
			t.Fatalf("after failed turn 1: effort=%q turns=%d, want low/0", effort, turns)
		}

		// The old high value cannot establish that high is still in force.
		s.Native, s.Effort = out.bound, "high"
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
			t.Fatalf("turn 2 recovery failed: %v", err)
		}
		if _, effort, turns := readFakeSession(t, dir, out.bound); effort != "high" || turns != 1 {
			t.Fatalf("after recovery turn 2: effort=%q turns=%d, want high/1", effort, turns)
		}
	})

	t.Run("reset to default recovers", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{
			Dir:            dir,
			Models:         []string{"fast"},
			ModelEfforts:   map[string][]string{"fast": {"low", "high"}},
			EffortID:       "thinking",
			OmitEffortOnce: true,
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		kept := NewKeptModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level")
		a.Setup, a.Config, a.DefaultModel, a.DefaultEffort, a.KeepDefaultEffort = kept.Keep, kept.KeepConfig, kept.DefaultModel, kept.DefaultEffort, kept.KeepDefaultEffort
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
		out := &output{}
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err == nil {
			t.Fatal("expected turn 1 to fail when effort option omitted")
		}
		if _, effort, turns := readFakeSession(t, dir, out.bound); effort != "low" || turns != 0 {
			t.Fatalf("after failed turn 1: effort=%q turns=%d, want low/0", effort, turns)
		}

		s.Native, s.Effort = out.bound, ""
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
			t.Fatalf("turn 2 reset recovery failed: %v", err)
		}
		if _, effort, turns := readFakeSession(t, dir, out.bound); effort != "high" || turns != 1 {
			t.Fatalf("after reset turn 2: effort=%q turns=%d, want high/1", effort, turns)
		}
	})

	t.Run("continued missing option keeps blocking", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{
			Dir:             dir,
			Models:          []string{"fast"},
			ModelEfforts:    map[string][]string{"fast": {"low", "high"}},
			OmitEffortOnSet: true,
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
		out := &output{}
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err == nil {
			t.Fatal("expected turn 1 to fail")
		}
		s.Native, s.Effort = out.bound, "high"
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err == nil {
			t.Fatal("expected turn 2 to keep failing when reply still omits effort")
		}
		if _, statErr := os.Stat(a.transcriptPath(out.bound)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("prompt written despite continued missing effort receipt, stat=%v", statErr)
		}
	})
}

func TestModelSwitchAfterFailedEffortWrite(t *testing.T) {
	t.Run("switch to effortless planner and return to fast", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{
			Dir:            dir,
			Modes:          []string{"default"},
			Models:         []string{"fast", "planner"},
			ModelEfforts:   map[string][]string{"fast": {"low", "high"}, "planner": {}},
			OmitEffortOnce: true,
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		kept := NewKeptModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level")
		a.Setup, a.Config, a.DefaultModel, a.DefaultEffort, a.KeepDefaultEffort = kept.Keep, kept.KeepConfig, kept.DefaultModel, kept.DefaultEffort, kept.KeepDefaultEffort

		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
		out := &output{}
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err == nil {
			t.Fatal("expected turn 1 on fast to fail when effort option omitted")
		}
		if model, effort, turns := readFakeSession(t, dir, out.bound); model != "fast" || effort != "low" || turns != 0 {
			t.Fatalf("after turn 1: model=%q effort=%q turns=%d, want fast/low/0", model, effort, turns)
		}

		s.Native, s.Model, s.Effort = out.bound, "planner", ""
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
			t.Fatalf("turn 2 on effortless planner failed: %v", err)
		}
		if model, _, turns := readFakeSession(t, dir, out.bound); model != "planner" || turns != 1 {
			t.Fatalf("after turn 2: model=%q turns=%d, want planner/1", model, turns)
		}
		if got := summary(items(t, a, s)); !strings.Contains(got, "Heard: two [default planner]") {
			t.Fatalf("turn 2 did not run on planner: %s", got)
		}

		s.Model, s.Effort = "fast", "low"
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "three"}, &output{}); err != nil {
			t.Fatalf("turn 3 back on fast failed: %v", err)
		}
		if model, effort, turns := readFakeSession(t, dir, out.bound); model != "fast" || effort != "low" || turns != 2 {
			t.Fatalf("after turn 3: model=%q effort=%q turns=%d, want fast/low/2", model, effort, turns)
		}
	})

	t.Run("returning to fast without an effort option keeps the reported level", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{
			Dir:             dir,
			Models:          []string{"fast", "planner"},
			ModelEfforts:    map[string][]string{"fast": {"low", "high"}, "planner": {}},
			OmitEffortOnSet: true,
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		kept := NewKeptModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level")
		a.Setup, a.Config, a.DefaultModel, a.DefaultEffort, a.KeepDefaultEffort = kept.Keep, kept.KeepConfig, kept.DefaultModel, kept.DefaultEffort, kept.KeepDefaultEffort

		// Turn 1: fast fails with missing effort receipt.
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "fast", Effort: "low"}
		out := &output{}
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err == nil {
			t.Fatal("expected turn 1 on fast to fail")
		}

		// Turn 2: planner genuinely has no effort and succeeds.
		s.Native, s.Model, s.Effort = out.bound, "planner", ""
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
			t.Fatalf("turn 2 on planner failed: %v", err)
		}
		if _, _, turns := readFakeSession(t, dir, out.bound); turns != 1 {
			t.Fatalf("after turn 2: turns=%d, want 1", turns)
		}

		s.Model, s.Effort = "fast", ""
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "three"}, &output{}); err != nil {
			t.Fatalf("return to fast without an effort option: %v", err)
		}
		if model, effort, turns := readFakeSession(t, dir, out.bound); model != "fast" || effort != "low" || turns != 2 {
			t.Fatalf("after return: model=%q effort=%q turns=%d, want fast/low/2", model, effort, turns)
		}
	})
}

// If switching models fails after the agent may have mutated server-side model,
// switching back to the previously cached model must not short-circuit.
func TestUncertainModelBlocksShortCircuitAndRecovers(t *testing.T) {
	t.Run("model switch back recovers", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{
			Dir:           dir,
			Modes:         []string{"default"},
			Models:        []string{"fast", "deep"},
			OmitModelOnce: true,
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "deep"}
		out := &output{}
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err == nil {
			t.Fatal("expected turn 1 to fail when model option omitted")
		}
		if model, _, turns := readFakeSession(t, dir, out.bound); model != "deep" || turns != 0 {
			t.Fatalf("after failed turn 1: model=%q turns=%d, want deep/0", model, turns)
		}

		// Cached model is still "fast", but model is uncertain so turn 2 must re-apply "fast".
		s.Native, s.Model = out.bound, "fast"
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err != nil {
			t.Fatalf("turn 2 recovery failed: %v", err)
		}
		if model, _, turns := readFakeSession(t, dir, out.bound); model != "fast" || turns != 1 {
			t.Fatalf("after recovery turn 2: model=%q turns=%d, want fast/1", model, turns)
		}
		if got := summary(items(t, a, s)); !strings.Contains(got, "Heard: two [default fast]") {
			t.Fatalf("turn 2 did not run on fast: %s", got)
		}
	})

	t.Run("continued missing model keeps blocking", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{
			Dir:            dir,
			Models:         []string{"fast", "deep"},
			OmitModelOnSet: true,
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "deep"}
		out := &output{}
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err == nil {
			t.Fatal("expected turn 1 to fail")
		}
		s.Native, s.Model = out.bound, "fast"
		if err := a.Turn(ctx(t), s, app.Prompt{Text: "two"}, &output{}); err == nil {
			t.Fatal("expected turn 2 to keep failing when reply still omits model")
		}
		if _, statErr := os.Stat(a.transcriptPath(out.bound)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("prompt written despite continued missing model receipt, stat=%v", statErr)
		}
	})
}

type probeDoneCtx struct {
	context.Context
	once   sync.Once
	joined chan struct{}
}

func (c *probeDoneCtx) Done() <-chan struct{} {
	c.once.Do(func() { close(c.joined) })
	return c.Context.Done()
}

// Concurrent cold-cache probes for the same model coalesce into one probe;
// if the leader is canceled, an active waiter retries and succeeds; if a waiter
// cancels, the leader and other waiters still succeed with one probe session.
func TestProbeFlightCoalescingAndCancellation(t *testing.T) {
	waitFlight := func(a *Agent, model string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			a.defEffortsMu.Lock()
			inFlight := a.probeFlight[model] != nil
			a.defEffortsMu.Unlock()
			if inFlight {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("probeFlight[%q] never started", model)
	}

	t.Run("leader cancel hands off to waiter", func(t *testing.T) {
		dir := t.TempDir()
		a := fake(t, fakeacp.Options{
			Dir:           dir,
			Models:        []string{"fast", "deep"},
			HangModelOnce: "deep",
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		p, err := a.process(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		cwd := t.TempDir()
		leaderCtx, cancelLeader := context.WithCancel(ctx(t))
		defer cancelLeader()

		type res struct {
			effort string
			err    error
		}
		leaderCh := make(chan res, 1)
		waiterCh := make(chan res, 1)
		go func() {
			e, err := a.learnDefaultEffort(leaderCtx, p, cwd, "deep")
			leaderCh <- res{e, err}
		}()

		// Wait until the leader's SetConfigOption has reached and cleared
		// HangModelOnce before starting the waiter and canceling the leader.
		var pending bool
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if b, err := os.ReadFile(filepath.Join(dir, "model.pending")); err == nil && len(b) > 0 {
				pending = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !pending {
			t.Fatal("leader probe model switch did not start")
		}

		waiterCtx := &probeDoneCtx{Context: ctx(t), joined: make(chan struct{})}
		go func() {
			e, err := a.learnDefaultEffort(waiterCtx, p, cwd, "deep")
			waiterCh <- res{e, err}
		}()
		select {
		case <-waiterCtx.joined:
		case <-time.After(5 * time.Second):
			t.Fatal("waiter did not coalesce onto leader flight")
		}
		cancelLeader()

		if r := <-leaderCh; !errors.Is(r.err, context.Canceled) {
			t.Fatalf("leader got (%q, %v), want context.Canceled", r.effort, r.err)
		}
		if r := <-waiterCh; r.err != nil || r.effort != "high" {
			t.Fatalf("waiter takeover got (%q, %v), want (high, nil)", r.effort, r.err)
		}
	})

	t.Run("waiter cancel does not disturb leader or sibling", func(t *testing.T) {
		gateFile := filepath.Join(t.TempDir(), "release")
		a := fake(t, fakeacp.Options{
			Models:    []string{"fast", "deep"},
			GateModel: map[string]string{"deep": gateFile},
		})
		a.ModelOption, a.EffortOption = "model", "thought_level"
		p, err := a.process(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		cwd := t.TempDir()
		type res struct {
			effort string
			err    error
		}
		leaderCh := make(chan res, 1)
		w1Ch := make(chan res, 1)
		w2Ch := make(chan res, 1)

		go func() {
			e, err := a.learnDefaultEffort(ctx(t), p, cwd, "deep")
			leaderCh <- res{e, err}
		}()
		waitFlight(a, "deep")

		w1Ctx, cancelW1 := context.WithCancel(ctx(t))
		go func() {
			e, err := a.learnDefaultEffort(w1Ctx, p, cwd, "deep")
			w1Ch <- res{e, err}
		}()
		go func() {
			e, err := a.learnDefaultEffort(ctx(t), p, cwd, "deep")
			w2Ch <- res{e, err}
		}()

		cancelW1()
		if r := <-w1Ch; !errors.Is(r.err, context.Canceled) {
			t.Fatalf("canceled waiter got (%q, %v), want context.Canceled", r.effort, r.err)
		}

		// Release the single gated probe; both leader and sibling waiter must succeed.
		if err := os.WriteFile(gateFile, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := <-leaderCh; r.err != nil || r.effort != "high" {
			t.Fatalf("leader got (%q, %v), want (high, nil)", r.effort, r.err)
		}
		if r := <-w2Ch; r.err != nil || r.effort != "high" {
			t.Fatalf("sibling waiter got (%q, %v), want (high, nil)", r.effort, r.err)
		}
		list, err := a.History(ctx(t), 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 {
			t.Fatalf("expected 1 coalesced probe session, got %d", len(list))
		}
	})
}

func TestFallbackEchoDoesNotChangeTheRequestedLevel(t *testing.T) {
	opened := newOpenSessions()
	opened.add("s", acp.SessionSetup{Modes: &acp.SessionModeState{
		CurrentModeID: "default", AvailableModes: []acp.SessionMode{{ID: "default"}, {ID: "edit"}},
	}}, map[string]string{"auto": "edit"}, "", false)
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

type resetOutput struct {
	output
	confirmed bool
}

func (o *resetOutput) EffortReset() { o.confirmed = true }

// With no named choices, a model switch or an explicit reset can require
// a different effort even if the agent still reports the old one.
func TestResumedEffortWithoutNamedModels(t *testing.T) {
	for _, tc := range []struct {
		name, model, want      string
		reset, unknown, ignore bool
		unconfirmed            bool
	}{
		{name: "unchanged", model: "saved", want: "low"},
		{name: "return after unconfirmed switch", model: "saved", unconfirmed: true, want: "high"},
		{name: "unconfirmed switch without default", model: "saved", unconfirmed: true, unknown: true, want: "low"},
		{name: "switch", model: "other", want: "high"},
		{name: "switch without default", model: "other", unknown: true, want: "low"},
		{name: "reset", model: "saved", reset: true, want: "high"},
		{name: "unknown default", model: "saved", reset: true, unknown: true, want: "low"},
		{name: "clear on default model", reset: true, unknown: true, want: "low"},
		{name: "ignored reset", model: "saved", reset: true, ignore: true, want: "low"},
		{name: "ignored after switch", model: "other", ignore: true, want: "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			first := fake(t, fakeacp.Options{Dir: dir, Models: []string{"saved"}})
			first.ModelOption, first.EffortOption = "model", "thought_level"
			s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "saved", Effort: "low"}
			out := &output{}
			if err := first.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
				t.Fatal(err)
			}
			first.Close()

			opts := fakeacp.Options{Dir: dir, OmitModelOnce: tc.unconfirmed}
			if tc.ignore {
				opts.IgnoreEffort = "high"
			}
			next := fake(t, opts)
			next.ModelOption, next.EffortOption, next.CheckResumedModel = "model", "thought_level", true
			wantModel := tc.model
			if wantModel == "" {
				wantModel = "saved"
				next.DefaultModel = func() string { return wantModel }
			}
			next.DefaultEffort = func(model string) (string, bool) {
				return "high", !tc.unknown && model == wantModel
			}
			s.Native, s.Model, s.Effort, s.ResetEffort = out.bound, tc.model, "", tc.reset
			if tc.unconfirmed {
				other := s
				other.Model = "other"
				if err := next.Turn(ctx(t), other, app.Prompt{Text: "switch"}, &output{}); err == nil || !strings.Contains(err.Error(), "did not confirm model") {
					t.Fatalf("expected unconfirmed switch, got %v", err)
				}
				if model, _, n := readFakeSession(t, dir, s.Native); model != other.Model || n != 1 {
					t.Fatalf("after unconfirmed switch: model=%q turns=%d", model, n)
				}
			}
			result := &resetOutput{}
			err := next.Turn(ctx(t), s, app.Prompt{Text: "two"}, result)
			if result.confirmed != (tc.reset && !tc.unknown && !tc.ignore) {
				t.Errorf("reset confirmed=%v", result.confirmed)
			}
			wantTurns := 2
			if tc.ignore {
				wantTurns = 1
				if err == nil || !strings.Contains(err.Error(), "did not switch to effort") {
					t.Fatalf("unconfirmed reset: %v", err)
				}
				// The model is now current, but its effort is still unconfirmed.
				if err := next.Turn(ctx(t), s, app.Prompt{Text: "retry"}, &output{}); err == nil || !strings.Contains(err.Error(), "did not switch to effort") {
					t.Fatalf("retry skipped the failed effort change: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if model, effort, n := readFakeSession(t, dir, s.Native); model != wantModel || effort != tc.want || n != wantTurns {
				t.Fatalf("native model=%q effort=%q turns=%d, want %s/%s/%d", model, effort, n, wantModel, tc.want, wantTurns)
			}
			if tc.reset && tc.unknown {
				next.DefaultEffort = func(string) (string, bool) { return "high", true }
				later := &resetOutput{}
				if err := next.Turn(ctx(t), s, app.Prompt{Text: "later"}, later); err != nil || !later.confirmed {
					t.Fatalf("reset after learning default: confirmed=%v err=%v", later.confirmed, err)
				}
				if _, effort, n := readFakeSession(t, dir, s.Native); effort != "high" || n != 3 {
					t.Fatalf("pending reset: effort=%q turns=%d", effort, n)
				}
			}
			if list, err := next.History(ctx(t), 10); err != nil || len(list) != 1 {
				t.Fatalf("unexpected probe: sessions=%d err=%v", len(list), err)
			}
		})
	}
}
