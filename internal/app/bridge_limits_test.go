package app

import (
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// limitsRow is what f keeps of id's plan limits, nil for nothing.
func (f *fixture) limitsRow(id string) *apppb.ProviderLimits {
	f.t.Helper()
	var row *apppb.ProviderLimits
	if err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
		b, ok, err := tx.Get(limits, id)
		if err != nil || !ok {
			return err
		}
		row = &apppb.ProviderLimits{}
		return proto.Unmarshal(b, row)
	}); err != nil {
		f.t.Fatal(err)
	}
	return row
}

func TestBridgedTurnsKeepTheAnsweringPlansLimits(t *testing.T) {
	one, two, _, twoNodes := newNodeFixtures(t, withBridges(t), func(a *App) {
		c := a.agent("gate").(*caller)
		a.gens.register(Offered{ID: "claude", Name: "Claude Code", Agent: &scopedAccountEngine{c}}, "")
	})
	// An account kept on two alone, as only its bridges reach it.
	two.must("provider.save", &apppb.SaveProvider{Id: account, Name: "Claude account",
		Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: tokenSecret, Local: true})
	id, key := bridgeTo(t, one, twoNodes.self, "claude", account)
	if status, body := one.ask(id, key, "limits"); status != 200 {
		t.Fatalf("bridged turn: %d %s", status, body)
	}
	row := two.limitsRow(account)
	if len(row.GetWindows()) != 1 || row.GetWindows()[0].GetUsedFraction() != 0.25 || row.GetWindows()[0].GetAgent() != "claude" {
		t.Fatalf("account's limits not kept where it answered: %v", row)
	}
	if one.limitsRow(account) != nil || one.limitsRow(id) != nil {
		t.Fatal("the asking Node kept limits of a plan it does not hold")
	}
	// The agent's own sign-in, its Node's own plan.
	id, key = bridgeTo(t, one, twoNodes.self, "claude", "")
	if status, body := one.ask(id, key, "limits"); status != 200 {
		t.Fatalf("bridged own turn: %d %s", status, body)
	}
	if len(two.limitsRow("home:claude").GetWindows()) != 1 || one.limitsRow("home:claude") != nil {
		t.Fatal("own sign-in's limits not kept on the answering Node alone")
	}
}
