package app

import (
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go/state"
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

// A turn through an Exit with no model chosen asks for the Exit's own
// default, not this Node's agent's; before the Exit has listed its models
// the turn is refused rather than left to this Node's default.
func TestATurnThroughAnExitAsksForTheExitsDefault(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, f, asking)
	if asking.app.cachedExitEngines(asking.ctx, p.ExitId) == nil {
		t.Fatal("the Exit's offer was not listed")
	}
	s := asking.session(sidA)
	s.Provider, s.Model = p.Id, ""
	start := func() string {
		t.Helper()
		var refused string
		if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
			var err error
			refused, err = asking.app.exitDefault(tx, s)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return refused
	}
	if refused := start(); refused != "" || s.GetModel() != "synthetic-model" {
		t.Fatalf("runs %q, refused %q", s.GetModel(), refused)
	}
	s.Model = ""
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error { return tx.Delete(exitOffers, p.ExitId) }); err != nil {
		t.Fatal(err)
	}
	if refused := start(); !strings.Contains(refused, "has not said") || s.GetModel() != "" {
		t.Fatalf("unlisted Exit runs %q, refused %q", s.GetModel(), refused)
	}
}
