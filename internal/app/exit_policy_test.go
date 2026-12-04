package app

import (
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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
