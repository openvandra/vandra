package app

import (
	"context"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// scopedAccountEngine gives the synthetic engine a Claude account's capability.
type scopedAccountEngine struct{ *caller }

func (*scopedAccountEngine) ClaudeAccount() bool { return true }
func (*scopedAccountEngine) Models(context.Context) ([]*apppb.Model, error) {
	return []*apppb.Model{{Id: "", Name: "Default", StandsFor: "Opus"}, {Id: "opus", Name: "Opus"}}, nil
}

func TestBridgeChoiceSurvivesAnAccountBecomingShared(t *testing.T) {
	one, two, _, twoNodes := newNodeFixtures(t, withBridges(t), func(a *App) {
		c := a.agent("gate").(*caller)
		a.gens.register(Offered{ID: "claude", Name: "Claude Code", Agent: &scopedAccountEngine{c}}, "")
	})
	m := &apppb.SaveProvider{Id: account, Name: "Claude account", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: tokenSecret, Local: true}
	two.must("provider.save", m)
	two.eventually("Claude models are listed", func() bool { return len(two.agentRow("claude").GetModels()) > 0 })
	two.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "claude", Off: proto.Bool(true)})
	one.app.pullAllProviders(one.ctx)
	if one.holds(account) {
		t.Fatal("local account reached the other Node")
	}
	for _, shared := range []bool{false, true} {
		if shared {
			m.Local, m.Secret = false, ""
			two.must("provider.save", m)
			one.eventually("account becomes shared", func() bool { return one.holds(account) })
		}
		var offered bool
		for _, e := range two.app.engines(two.ctx).GetEngines() {
			if e.GetAgent() == "claude" {
				if len(e.GetModels()) != 0 {
					t.Fatal("disabled own sign-in was offered")
				}
				for _, p := range e.GetProviders() {
					if p.GetId() == account {
						offered = true
						if len(p.GetModels()) != 0 || len(e.GetCatalog()) != 2 || e.GetCatalog()[1].GetId() != "opus" || e.GetCatalog()[1].GetName() != "Opus" || e.GetCatalog()[0].GetStandsFor() != "Opus" {
							t.Fatalf("account bridge has no selectable model: %v", p)
						}
					}
				}
			}
		}
		if !offered {
			t.Fatalf("account not offered, shared=%v", shared)
		}
		id, _ := bridgeTo(t, one, twoNodes.self, "claude", account)
		one.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(id), Model: proto.String("opus"), Effort: proto.String("")})
		if s := one.session(sidA); s.GetProvider() != id || s.GetModel() != "opus" {
			t.Fatalf("choice did not stick: %v", s)
		}
		p := one.storedProvider(id)
		if p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE || p.GetEngineProvider() != account || p.GetName() == "" {
			t.Fatalf("bridge not listed: %v", p)
		}
		two.app.pullAllProviders(two.ctx)
		if two.holds(id) {
			t.Fatal("bridge left its owning Node")
		}
	}
}
