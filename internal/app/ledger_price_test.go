package app

import (
	"context"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// putPriced records providers ps and, for session s1 of agent m, turns
// one second apart from now, each through the provider named.
func (f *ledgerFixture) putPriced(ps []*apppb.Provider, through ...string) {
	f.t.Helper()
	done := &apppb.TurnOutcome{Status: apppb.TurnStatus_TURN_STATUS_COMPLETED}
	err := f.app.srv.Update(context.Background(), func(tx state.Tx) error {
		for _, p := range ps {
			b, err := proto.Marshal(p)
			if err != nil {
				return err
			}
			if err := tx.Put(providers, p.GetId(), b); err != nil {
				return err
			}
		}
		if err := tx.Put(natives, pastID("m", "s1"), []byte("v1")); err != nil {
			return err
		}
		if err := saveSession(tx, &apppb.Session{Id: "v1", Agent: "m", Native: "s1", Turns: int64(len(through))}); err != nil {
			return err
		}
		for i, id := range through {
			start := (now + int64(10*i)) * 1000
			// Recorded unpriced, as a bridge's turn was before it was priced.
			r := &apppb.Turn{Id: turnID(int64(i + 1)), StartedMs: start, EndedMs: start + 5000, Outcome: done,
				Provider: proto.String(id), Priced: &apppb.Turn_Unpriced{Unpriced: true}}
			if err := saveTurn(tx, "v1", r); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func relayAt(ref *apppb.PriceReference) *apppb.Provider {
	return &apppb.Provider{Id: "relay", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target: &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: &apppb.ManualTarget{BaseUrl: "https://relay.example/", PriceReference: ref}}}}
}

// A bridge's turns are priced at public prices, as this Node's own
// sign-in's are, those recorded unpriced before included; a relay's are
// not, and say why, until a reference is set for it, when they are
// priced as an estimate.
func TestLedgerPricesBridgesAndRelaysOnlyByReference(t *testing.T) {
	f := newLedgerFixture(t)
	bridge := &apppb.Provider{Id: "bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Engine: "claude"}
	f.putPriced([]*apppb.Provider{bridge, relayAt(nil)}, "bridge", "relay")
	f.write("s1",
		meterLine{ID: "bridged", At: now + 1, Model: priced, In: 1e6},
		meterLine{ID: "relayed", At: now + 11, Model: priced, In: 1e6},
	)
	f.pass()
	m := f.session("s1").GetModels()[0]
	if m.GetRequests() != 2 || m.GetUnpriced() != 1 || m.GetWhy().GetEndpoint() != 1 || m.GetCost() <= 0 || m.GetEstimated() != 0 {
		t.Fatalf("models: %v", m)
	}
	bridged := m.GetCost()

	f.putPriced([]*apppb.Provider{relayAt(&apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}})}, "bridge", "relay")
	f.pass()
	m = f.session("s1").GetModels()[0]
	if m.GetRequests() != 2 || m.GetUnpriced() != 0 || m.GetEstimated() != bridged || m.GetCost() != 2*bridged {
		t.Fatalf("with a reference: %v", m)
	}
}

// Outside a turn of this Node's, a request is priced as the Vandra
// provider the agent's record names, as a Codex subagent's through a
// bridge; through one gone it is not priced. A provider of the agent's
// own configuration is priced at the reference set for it.
func TestLedgerPricesRequestsAsTheProviderTheirRecordNames(t *testing.T) {
	f := newLedgerFixture(t)
	f.putPriced([]*apppb.Provider{{Id: "bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Engine: "codex"}})
	f.write("s1",
		meterLine{ID: "a", At: now, Model: priced, In: 1e6, Provider: "vandra-bridge-0a1b2c3d", Through: "bridge"},
		meterLine{ID: "b", At: now, Model: priced, In: 1e6, Provider: "vandra-gone-0a1b2c3d", Through: "gone"},
		meterLine{ID: "c", At: now, Model: priced, In: 1e6, Provider: "own-relay"},
	)
	f.pass()
	m := f.session("s1").GetModels()[0]
	if m.GetRequests() != 3 || m.GetUnpriced() != 2 || m.GetWhy().GetEndpoint() != 1 || m.GetCost() <= 0 {
		t.Fatalf("models: %v", m)
	}
	if err := f.app.srv.Update(context.Background(), func(tx state.Tx) error {
		return f.app.setPriceReference(tx, &apppb.SetPriceReference{Provider: "own-relay", Reference: &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "anthropic"}}})
	}); err != nil {
		t.Fatal(err)
	}
	f.pass()
	m = f.session("s1").GetModels()[0]
	if m.GetUnpriced() != 1 || m.GetEstimated() <= 0 || m.GetEstimated() >= m.GetCost() {
		t.Fatalf("with a reference: %v", m)
	}
}

// A cache write of a lifetime the record does not say is not priced
// where the model's prices differ by lifetime, and says so.
func TestLedgerSaysACacheLifetimeIsMissing(t *testing.T) {
	f := newLedgerFixture(t)
	f.write("s1", meterLine{ID: "a", At: now, Model: priced, In: 1, Unstated: 1000})
	f.pass()
	if m := f.session("s1").GetModels()[0]; m.GetUnpriced() != 1 || m.GetWhy().GetCacheLifetime() != 1 {
		t.Fatalf("models: %v", m)
	}
}

// A bridge to a relay of the Network is not priced; once the relay is
// deleted, or before it is synced, how to price it is not known, and its
// turns stay as recorded, never priced at public prices instead.
func TestLedgerKeepsABridgesTurnsAsRecordedOnceItsProviderIsGone(t *testing.T) {
	f := newLedgerFixture(t)
	bridge := &apppb.Provider{Id: "bridge", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Engine: "pi", EngineProvider: "relay"}
	f.putPriced([]*apppb.Provider{bridge, relayAt(nil)}, "bridge")
	f.write("s1", meterLine{ID: "a", At: now + 1, Model: priced, In: 1e6})
	f.pass()
	if m := f.session("s1").GetModels()[0]; m.GetUnpriced() != 1 || m.GetWhy().GetEndpoint() != 1 {
		t.Fatalf("models: %v", m)
	}
	if err := f.app.srv.Update(context.Background(), func(tx state.Tx) error { return tx.Delete(providers, "relay") }); err != nil {
		t.Fatal(err)
	}
	f.pass()
	if m := f.session("s1").GetModels()[0]; m.GetUnpriced() != 1 || m.GetCost() != 0 {
		t.Fatalf("with the relay gone: %v", m)
	}

	// With nothing recorded, a turn through it is not priced either.
	book := newPriceBook(map[string]*apppb.Provider{"bridge": bridge}, nil)
	if got := book.turn(&apppb.Turn{Provider: proto.String("bridge")}); got != (turnPrice{unpriced: true}) {
		t.Fatalf("an unrecorded turn is priced %+v", got)
	}
	if got := book.turn(&apppb.Turn{Provider: proto.String("bridge"), Priced: &apppb.Turn_PricedAt{PricedAt: "deepseek"}}); got != (turnPrice{at: "deepseek"}) {
		t.Fatalf("a recorded turn is priced %+v", got)
	}
}

// A turn through a bridge to a provider of its Network this Node does not
// hold is recorded as its answering Node lists it: an endpoint, whose
// prices are not seen, by publisher as an estimate; an account by
// publisher; one not listed not at all.
func TestABridgesTurnToAnEndpointNotHeldIsAnEstimate(t *testing.T) {
	f := newLedgerFixture(t)
	bridge := func(id, provider string) *apppb.Provider {
		return &apppb.Provider{Id: id, Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: "n", Engine: "pi", EngineProvider: provider}
	}
	ps := []*apppb.Provider{bridge("to-endpoint", "remote-endpoint"), bridge("to-account", "remote-account"), bridge("to-gone", "gone")}
	f.putPriced(ps)
	cases := map[string]turnPrice{
		"to-endpoint": {publisher: true, estimate: true},
		"to-account":  {publisher: true},
		"to-gone":     {unpriced: true},
	}
	if err := f.app.srv.Update(context.Background(), func(tx state.Tx) error {
		if err := putMessage(tx, bridgeOffers, "n", &apppb.Engines{Engines: []*apppb.Engine{{Agent: "pi", Providers: []*apppb.EngineProvider{
			{Id: "remote-endpoint", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT},
			{Id: "remote-account", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT},
		}}}}); err != nil {
			return err
		}
		for id, want := range cases {
			got, err := priceThrough(tx, &Provider{ID: id})
			if err != nil {
				return err
			}
			if got != want {
				t.Errorf("a turn through %s is recorded %+v, want %+v", id, got, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// What it recorded stands while the provider is not held.
	book := newPriceBook(map[string]*apppb.Provider{"to-endpoint": ps[0]}, nil)
	est := &apppb.Turn{Provider: proto.String("to-endpoint")}
	turnPrice{publisher: true, estimate: true}.record(est)
	if got := book.turn(est); got != (turnPrice{publisher: true, estimate: true}) {
		t.Fatalf("a recorded estimate is priced %+v", got)
	}
}
