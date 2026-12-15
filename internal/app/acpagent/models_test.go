package acpagent

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Bowl42/vandra/internal/app/acp"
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
