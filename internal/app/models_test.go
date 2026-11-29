package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/prices"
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
	f.must("session.model", &apppb.SetModel{SessionId: sid})
	f.must("session.send", send("two"))
	f.started("two")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.agent.models, "big/high", "/")
}

func TestModelsNotOfferedAreTheUsersToName(t *testing.T) {
	f := newModeledFixture(t)
	create(f)
	// One not listed takes no effort, and must look like a model's id.
	f.reject("invalid", "session.model", &apppb.SetModel{SessionId: sid, Model: "small", Effort: "low"})
	f.reject("invalid", "session.model", &apppb.SetModel{SessionId: sid, Model: "has space"})
	f.reject("invalid", "session.model", &apppb.SetModel{SessionId: sid, Model: "big", Effort: "max"})
	f.reject("invalid", "session.model", &apppb.SetModel{SessionId: sid, Effort: "low"}) // the default has none
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Id: "b" + sid[1:], Title: "t", Cwd: t.TempDir(), Model: "small", Effort: "low"})
	if s := f.session(sid); s.GetModel() != "" || s.GetEffort() != "" {
		t.Fatalf("changed to %q/%q", s.GetModel(), s.GetEffort())
	}
	f.must("session.model", &apppb.SetModel{SessionId: sid, Model: "big", Effort: "low"})
	if s := f.session(sid); s.GetModel() != "big" || s.GetEffort() != "low" {
		t.Fatalf("session uses %q/%q", s.GetModel(), s.GetEffort())
	}
	f.must("session.model", &apppb.SetModel{SessionId: sid, Model: "claude-next[1m]"})
	f.must("session.send", send("one"))
	f.started("one")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.agent.models, "claude-next[1m]/")
}

func TestAgentsWithoutModelsTakeOnlyTheirDefault(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.reject("invalid", "session.model", &apppb.SetModel{SessionId: sid, Model: "big"})
	f.must("session.model", &apppb.SetModel{SessionId: sid})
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

// aliased resolves "alias" to a model the prices know.
type aliased struct{ Agent }

func (aliased) Resolve(id string) string {
	if id == "alias" {
		return "claude-x-1"
	}
	return ""
}

func TestModelsTakeTheirFamilyFromThePrices(t *testing.T) {
	c, err := prices.FromModelsDev([]byte(`{
		"anthropic":{"models":{"claude-x-1":{"family":"claude-x","cost":{"input":1,"output":2}}}},
		"openai":{"models":{"gpt-x":{"family":"gpt","cost":{"input":1,"output":2}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	a := &App{}
	a.prices.Store(prices.New(c))
	got := a.withFamilies(aliased{}, []*apppb.Model{{Id: "alias"}, {Id: "gpt-x"}, {Id: "unknown"}})
	for i, want := range []string{"claude-x", "gpt", ""} {
		if f := got[i].GetFamily(); f != want {
			t.Errorf("%s: family %q, want %q", got[i].GetId(), f, want)
		}
	}
}
