package app

import (
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
)

func TestExitPolicyReflectsNodeRestrictionsAndOwnConfiguration(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.gens.register(Offered{ID: "claude", Name: "Synthetic", Agent: a.agent("gate")}, "") })
	f.stop()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, agents, "claude", &apppb.Agent{Restrictions: &apppb.AgentRestrictions{Restricted: true}})
	}); err != nil {
		t.Fatal(err)
	}
	policy := f.app.ExitPolicy(f.ctx)
	if policy[0].Bridges || policy[0].Own {
		t.Fatal("restricted account lent")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := putMessage(tx, agents, "claude", &apppb.Agent{}); err != nil {
			return err
		}
		return tx.Put(ownsOff, "claude", nil)
	}); err != nil {
		t.Fatal(err)
	}
	policy = f.app.ExitPolicy(f.ctx)
	if !policy[0].Bridges || policy[0].Own {
		t.Fatal("own configuration policy lost")
	}
	if policy[1].Bridges || policy[1].Own {
		t.Fatal("absent agent lent")
	}
}

func TestExitPolicyRotatesHomeVersionOnlyOnAccountChange(t *testing.T) {
	a := New(Offered{ID: "codex", Name: "Synthetic", Agent: &gate{}})
	srv := openState(a, memStore())
	defer func() { _ = srv.Close() }()
	save := func(label string) string {
		t.Helper()
		limitsMust(t, srv.Update(t.Context(), func(tx state.Tx) error {
			return saveAccount(tx, "codex", &apppb.AgentAccount{Label: label}, nil)
		}))
		policy := a.ExitPolicy(t.Context())[1]
		if policy.HomeAccount != exit.AccountDigest(&apppb.AgentAccount{Label: label}) {
			t.Fatal("policy omitted account identity")
		}
		return policy.HomeVersion
	}
	first := save("first")
	second := save("second")
	if first == second || save("second") != second {
		t.Fatal("home version did not track account changes")
	}
}
