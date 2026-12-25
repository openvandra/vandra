package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// modeledGate offers a default and one model with two efforts.
type modeledGate struct{ *gate }

func (modeledGate) Models(context.Context) ([]*apppb.Model, error) {
	return []*apppb.Model{
		{Id: "", Name: "Default"},
		{Id: "big", Name: "Big", Efforts: []*apppb.Effort{{Id: "low"}, {Id: "high"}}},
	}, nil
}

func newModeledFixture(t *testing.T) *fixture {
	return waitModels(t, newFixtureWith(t, func(g *gate) Agent { return modeledGate{g} }))
}

// waitModels waits for f's agent's models, which come from a loop of
// their own.
func waitModels(t *testing.T, f *fixture) *fixture {
	for {
		a := &apppb.Agent{}
		if err := proto.Unmarshal(f.rows(agents)["gate"], a); err != nil {
			t.Fatal(err)
		}
		if len(a.GetModels()) == 2 {
			return f
		}
		if f.ctx.Err() != nil {
			t.Fatal("models never published")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSessionsUseTheModelChosen(t *testing.T) {
	f := newModeledFixture(t)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Model: "big", Effort: "high"})
	f.must("session.send", send("one"))
	f.started("one")
	f.agent.release <- nil
	f.waitIdle(sid)

	// A change takes effect from the next turn; empty is the default.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
	f.must("session.send", send("two"))
	f.started("two")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.agent.models, "big/high", "/")
}

func TestEffortOnlyUsesLatestSessionModel(t *testing.T) {
	f := newModeledFixture(t)
	create(f)
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("high")})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("max")})
	if s := f.session(sid); s.GetModel() != "big" || s.GetEffort() != "high" {
		t.Fatalf("session uses %q/%q", s.GetModel(), s.GetEffort())
	}
}

func TestModelsNotOfferedAreTheUsersToName(t *testing.T) {
	f := newModeledFixture(t)
	create(f)
	// One not listed takes no effort, and must look like a model's id.
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("small"), Effort: proto.String("low"), Provider: proto.String("")})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("has space"), Provider: proto.String(""), Effort: proto.String("")})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big"), Effort: proto.String("max"), Provider: proto.String("")})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("low"), Provider: proto.String(""), Model: proto.String("")}) // the default has none
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Id: "b" + sid[1:], Title: "t", Cwd: t.TempDir(), Model: "small", Effort: "low"})
	if s := f.session(sid); s.GetModel() != "" || s.GetEffort() != "" {
		t.Fatalf("changed to %q/%q", s.GetModel(), s.GetEffort())
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big"), Effort: proto.String("low"), Provider: proto.String("")})
	if s := f.session(sid); s.GetModel() != "big" || s.GetEffort() != "low" {
		t.Fatalf("session uses %q/%q", s.GetModel(), s.GetEffort())
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("claude-next[1m]"), Provider: proto.String(""), Effort: proto.String("")})
	f.must("session.send", send("one"))
	f.started("one")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.agent.models, "claude-next[1m]/")
}

func TestAgentsWithoutModelsTakeOnlyTheirDefault(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big"), Provider: proto.String(""), Effort: proto.String("")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
}

func TestOfferedModelTextIsBounded(t *testing.T) {
	long := strings.Repeat("x", 1000)
	got := bounded([]*apppb.Model{{Id: long, Name: long, Description: long, StandsFor: long, Price: long,
		Efforts: []*apppb.Effort{{Id: long, Name: long, Description: long}}}})[0]
	e := got.GetEfforts()[0]
	for _, s := range []string{got.GetId(), got.GetName(), got.GetDescription(), got.GetStandsFor(), got.GetPrice(), e.GetId(), e.GetName(), e.GetDescription()} {
		if len(s) != maxModelText {
			t.Fatalf("model text of %d bytes", len(s))
		}
	}
}

func TestModelsTakeTheirFamilyFromThePrices(t *testing.T) {
	c, err := prices.FromModelsDev([]byte(`{
		"anthropic":{"models":{"claude-x-1":{"family":"claude-x","cost":{"input":1,"output":2}}}},
		"openai":{"models":{"gpt-x":{"family":"gpt","cost":{"input":1,"output":2}},
			"gpt-free":{"family":"gpt","cost":{"input":0,"output":0}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	a := &App{}
	a.prices.Store(prices.New(c))
	got := a.withFamilies([]*apppb.Model{
		{StandsFor: "X 1"},
		{Id: "claude-x-1", Name: "X 1"},
		{Id: "alias-x", Resolved: "gpt-x"},
		{Id: "gpt-x", Price: "$9/$18 per Mtok"},
		{Id: "gpt-free"},
		{Id: "unknown"},
	})
	wantFamilies := []string{"claude-x", "claude-x", "gpt", "gpt", "gpt", ""}
	wantPrices := []string{"$1/$2 per Mtok", "$1/$2 per Mtok", "$1/$2 per Mtok", "$9/$18 per Mtok", "Free", ""}
	for i := range got {
		if f := got[i].GetFamily(); f != wantFamilies[i] {
			t.Errorf("%s: family %q, want %q", got[i].GetId(), f, wantFamilies[i])
		}
		if p := got[i].GetPrice(); p != wantPrices[i] {
			t.Errorf("%s: price %q, want %q", got[i].GetId(), p, wantPrices[i])
		}
	}
}

func TestModelPriceSummaryKeepsInputAndOutputInSameTier(t *testing.T) {
	c, err := prices.FromModelsDev([]byte(`{"openai":{"models":{
		"gpt-x":{"cost":{"input":1,"output":2,
			"tiers":[{"input":100,"output":200,"tier":{"type":"context","size":2000}},
			         {"input":10,"output":20,"tier":{"type":"context","size":1000}}],
			"context_over_200k":{"input":1000,"output":2000}}},
		"gpt-y":{"cost":{"input":1,"output":2,"context_over_200k":{"input":100}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	a := &App{}
	a.prices.Store(prices.New(c))
	got := a.withFamilies([]*apppb.Model{
		{Id: "gpt-x"},
		{Id: "gpt-y"},
	})
	want := []string{
		"$1/$2 per Mtok ($10/$20 over 1k, $100/$200 over 2k)",
		"$1/$2 per Mtok ($100/$2 over 200k)",
	}
	for i := range got {
		if p := got[i].GetPrice(); p != want[i] {
			t.Errorf("%s: price %q, want %q", got[i].GetId(), p, want[i])
		}
	}
}
