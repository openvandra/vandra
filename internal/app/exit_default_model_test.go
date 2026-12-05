package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

// A session through an Exit chooses only among the ids the Exit offers:
// another is refused, and none chosen names the Exit's own first rather
// than leave it to this Node's agent, whose default the Exit may refuse.
func TestExitSessionChoosesOnlyOfferedModels(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, f, asking)
	if asking.app.cachedExitEngines(asking.ctx, p.ExitId) == nil {
		t.Fatal("the Exit's offer was not listed")
	}
	asking.reject("invalid", "session.model", &apppb.SetModel{SessionId: sidA, Provider: p.Id, Model: "claude-not-offered"})
	asking.must("session.model", &apppb.SetModel{SessionId: sidA, Provider: p.Id, Model: "claude-x"})
	if s := asking.session(sidA); s.GetModel() != "claude-x" || s.GetCustomModel() {
		t.Fatalf("session runs %q, custom %v", s.GetModel(), s.GetCustomModel())
	}
	asking.must("session.model", &apppb.SetModel{SessionId: sidA, Provider: p.Id})
	if s := asking.session(sidA); s.GetModel() != "synthetic-model" {
		t.Fatalf("the default names %q", s.GetModel())
	}
}
