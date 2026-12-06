package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestBridgeEffortsUseTheAnsweringCatalog(t *testing.T) {
	f, lender, _, lenderNodes := newNodeFixtures(t, withBridges(t))
	f.waitBridges()
	lender.waitBridges()
	f.app.mu.Lock()
	f.app.models["gate"] = []*apppb.Model{{Id: "local", Efforts: []*apppb.Effort{{Id: "high"}}}}
	f.app.mu.Unlock()
	lender.app.mu.Lock()
	lender.app.models["gate"] = []*apppb.Model{{Id: "foreign-model", Efforts: []*apppb.Effort{{Id: "persistent"}, {Id: "high"}}}}
	lender.app.mu.Unlock()
	id, err := f.app.openBridge(f.ctx, &apppb.OpenBridge{Node: lenderNodes.self.String(), Engine: "gate"})
	if err != nil {
		t.Fatal(err)
	}
	f.must("session.model", &apppb.SetModel{SessionId: sidA, Provider: id, Model: "foreign-model", Effort: "persistent"})
	f.reject("invalid", "session.model", &apppb.SetModel{SessionId: sidA, Provider: id, Model: "foreign-model", Effort: "low"})
	for _, effort := range []string{"persistent", "high"} {
		r := SessionRef{Effort: effort, Provider: &Provider{Bridged: true}}
		f.app.bridgeEffort("gate", &r)
		want := effort
		if effort == "persistent" {
			want = ""
		}
		if r.Effort != want {
			t.Fatalf("CLI effort %q, want %q", r.Effort, want)
		}
	}
}
