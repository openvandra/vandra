package acpagent

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/acp"
)

func setupOf(t *testing.T, raw string) acp.SessionSetup {
	t.Helper()
	var s acp.SessionSetup
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func unprobed(k *KeptModels) []string {
	models, _ := k.Unprobed()
	return models
}

// A probed agent's models lend each other no levels: one not yet probed
// offers none, so none is asked of it.
func TestAModelNotYetProbedOffersNoLevels(t *testing.T) {
	k := NewProbedModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level", "1")
	k.Keep(setupOf(t, `{"configOptions":[
		{"id":"model","type":"select","currentValue":"planner","options":[{"value":"fast"},{"value":"planner"}]},
		{"id":"reasoning","category":"thought_level","type":"select","currentValue":"mid","options":[{"value":"low"},{"value":"mid"}]}]}`), true)
	models, err := k.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 || len(models[0].GetEfforts()) != 2 || len(models[2].GetEfforts()) != 2 {
		t.Fatalf("default or planner levels: %v", models)
	}
	if len(models[1].GetEfforts()) != 0 || !slices.Equal(unprobed(k), []string{"fast"}) || k.Complete() {
		t.Fatalf("fast, not probed, has levels %v", models[1].GetEfforts())
	}
}

// A resumed session runs the model it was left on, so its levels are
// that model's and never the default's.
func TestAResumedSessionsLevelsAreNotTheDefaults(t *testing.T) {
	k := NewProbedModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level", "1")
	k.Keep(setupOf(t, `{"configOptions":[
		{"id":"model","type":"select","currentValue":"fixed","options":[{"value":"planner"},{"value":"fixed"}]},
		{"id":"thought_level","type":"select","currentValue":"low","options":[{"value":"low"}]}]}`), false)
	models, err := k.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models[0].GetEfforts()) != 0 || len(models[1].GetEfforts()) != 0 || len(models[2].GetEfforts()) != 1 {
		t.Fatalf("levels %v", models)
	}
	if k.Complete() {
		t.Fatal("the default's levels were taken as known")
	}
}

// A new session says the default's model and levels together: neither is
// kept from a session before, even where it offers no choice of either.
func TestANewSessionSaysTheDefaultsModelAndLevelsTogether(t *testing.T) {
	k := NewProbedModels(filepath.Join(t.TempDir(), "models.json"), "model", "thought_level", "1")
	k.Keep(setupOf(t, `{"configOptions":[
		{"id":"model","type":"select","currentValue":"a","options":[{"value":"a"},{"value":"b"}]},
		{"id":"thought_level","type":"select","currentValue":"low","options":[{"value":"low"}]}]}`), true)
	k.Keep(setupOf(t, `{"configOptions":[
		{"id":"thought_level","type":"select","currentValue":"high","options":[{"value":"high"}]}]}`), true)
	if got := k.DefaultModel(); got != "" {
		t.Errorf("default model kept from a session before: %q", got)
	}
	if models, _ := k.Models(t.Context()); len(models[0].GetEfforts()) != 1 || models[0].GetEfforts()[0].GetId() != "high" {
		t.Errorf("default levels %v", models[0].GetEfforts())
	}
	k.Keep(setupOf(t, `{"configOptions":[
		{"id":"model","type":"select","currentValue":"b","options":[{"value":"a"},{"value":"b"}]}]}`), true)
	k.Keep(setupOf(t, `{}`), true)
	if got := k.DefaultModel(); got != "" {
		t.Errorf("default model kept from a session before: %q", got)
	}
	if models, _ := k.Models(t.Context()); len(models[0].GetEfforts()) != 0 {
		t.Errorf("default levels kept from a session before: %v", models[0].GetEfforts())
	}
}

func TestKeptModelsSetResolverPopulatesResolved(t *testing.T) {
	k := NewKeptModels(filepath.Join(t.TempDir(), "kept.json"), "model", "thought_level")
	k.SetResolver(func(raw string) (string, string) {
		if raw == "gemini-pro-orchestrator-neon" {
			return "google", "gemini-4-neon"
		}
		return "", raw
	})
	k.Keep(setupOf(t, `{"configOptions":[
		{"id":"model","type":"select","currentValue":"gemini-pro-orchestrator-neon","options":[
			{"value":"gemini-pro-orchestrator-neon","name":"Orchestrator (Neon)"},
			{"value":"gemini-4-neon","name":"Gemini 4 Neon"}
		]}]}`), true)
	models, err := k.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %v", models)
	}
	if models[1].GetId() != "gemini-pro-orchestrator-neon" || models[1].GetResolved() != "gemini-4-neon" {
		t.Errorf("orchestrator model = %v, want resolved gemini-4-neon", models[1])
	}
	if models[2].GetId() != "gemini-4-neon" || models[2].GetResolved() != "" {
		t.Errorf("direct model = %v, want empty resolved", models[2])
	}
}
