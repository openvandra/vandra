package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestAProviderStandsInForAnOwnConfigurationTurnedOff(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	f.must("provider.save", endpoint("relay-model"))
	agent := f.session(sidA).GetAgent()
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: agent, Off: proto.Bool(true)})
	f.reject("unavailable", "agent.setOwn", &apppb.SetAgentOwn{Agent: "elsewhere", Off: proto.Bool(true)})

	// With no provider chosen yet, nothing stands in: the turn is refused.
	f.must("session.send", &apppb.SendMessage{SessionId: sidA, Text: "hello", SentId: sentFirst})
	f.waitIdle(sidA)
	if s := f.session(sidA); s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || !strings.Contains(s.GetLastTurn().GetError(), "is off") {
		t.Fatalf("ran on its own configuration: %v", s.GetLastTurn())
	}

	// Refused after acceptance, its prompt and device id still have a record.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		r, ok, err := loadTurn(tx, sidA, turnID(1))
		if err != nil {
			return err
		}
		if !ok || r.GetPrompt() != "hello" || r.GetSentId() != sentFirst ||
			!r.GetUnrecorded() || r.GetStartedMs() != 0 || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
			t.Fatalf("lost refused message: %v", r)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Not chosen anew; once a provider was, it stands in where the own
	// configuration was chosen before, as that session's choice.
	f.must("session.update", &apppb.UpdateSession{SessionId: sidB, Provider: proto.String(pid), Model: proto.String("relay-model"), Effort: proto.String("")})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sidB, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: agent, Id: "cccccccccccccccccccccccccc", Title: "c", Cwd: t.TempDir()})
	f.send(sidA, "again")
	f.waitIdle(sidA)
	if s := f.session(sidA); s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || s.GetProvider() != pid || s.GetModel() != "relay-model" {
		t.Fatalf("no provider stood in: %v, provider %q model %q", s.GetLastTurn(), s.GetProvider(), s.GetModel())
	}

	// A session it starts runs through the provider last used; one asking
	// for the own configuration is refused.
	f.send(sidB, `call session_create {"prompt":"go","provider":"own"}`)
	f.waitIdle(sidB)
	if said := f.said(sidB); !strings.Contains(said, "is off") {
		t.Fatalf("B said %q", said)
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sidB, Provider: proto.String(pid), Model: proto.String("relay-model"), Effort: proto.String("")})
	got := f.call(sidB, "session_create", map[string]any{"prompt": "go", "agent": agent, "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if s := f.session(p.Session.String()); s.GetProvider() != pid {
		t.Fatalf("started on %q", s.GetProvider())
	}

	// Still off once the Node starts again, its agents' rows rebuilt.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Delete(agents, agent) }); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sidB, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
	for deadline := time.Now().Add(4 * time.Second); !f.agentRow(agent).GetOwnOff(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("on again after a restart: %v", f.agentRow(agent))
		}
	}

	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: agent, Off: proto.Bool(false)})
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
}

type ownProvidersGate struct{ *gate }

func (ownProvidersGate) Models(context.Context) ([]*apppb.Model, error) {
	return []*apppb.Model{{Id: "opaque/model/one"}, {Id: "opaque/model/two"}}, nil
}

func (ownProvidersGate) ModelCatalog(context.Context) (*apppb.PluginModels, error) {
	return &apppb.PluginModels{
		Models: []*apppb.Model{{Id: "opaque/model/one"}, {Id: "opaque/model/two"}},
		OwnProviders: []*apppb.AgentOwnProvider{
			{Id: "magpie", Name: "Magpie", Models: []string{"opaque/model/one"}},
			{Id: "sanai", Name: "Sanai", Models: []string{"opaque/model/two"}},
		},
	}, nil
}

// Hiding one of an agent's own providers takes its models out of the
// picker without stopping the agent using them, and survives a restart.
func TestAnOwnProviderCanBeHiddenFromThePicker(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return ownProvidersGate{g} })
	f.eventually("models are published", func() bool {
		return len(f.agentRow("gate").GetModels()) == 2
	})
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Provider: proto.String("magpie"), Show: proto.Bool(false)})
	row := f.agentRow("gate")
	if !slices.Equal(row.GetOwnHiddenProviders(), []string{"magpie"}) || len(row.GetModels()) != 1 || row.GetModels()[0].GetId() != "opaque/model/two" {
		t.Fatalf("magpie hidden: %v %v", row.GetOwnHiddenProviders(), row.GetModels())
	}
	catalog := (exitAdapter{f.app}).Models(f.ctx)["gate"]
	if len(catalog) != 1 || catalog[0].GetId() != "opaque/model/two" {
		t.Fatalf("bridge catalog includes models of a hidden provider: %v", catalog)
	}
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Provider: proto.String("magpie"), Show: proto.Bool(true)})
	row = f.agentRow("gate")
	if len(row.GetOwnHiddenProviders()) != 0 || len(row.GetModels()) != 2 {
		t.Fatalf("magpie shown again: %v %v", row.GetOwnHiddenProviders(), row.GetModels())
	}
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Provider: proto.String("magpie"), Show: proto.Bool(false)})
	f.stop()
	f.restart()
	f.eventually("hidden own provider survives a restart", func() bool {
		row := f.agentRow("gate")
		return slices.Equal(row.GetOwnHiddenProviders(), []string{"magpie"}) && len(row.GetModels()) == 1 && row.GetModels()[0].GetId() == "opaque/model/two"
	})
}

type slashModelsGate struct{ *gate }

func (slashModelsGate) Models(context.Context) ([]*apppb.Model, error) {
	return []*apppb.Model{{Id: "provider/model/with/slashes"}}, nil
}

func TestUndeclaredProviderMetadataDoesNotParseModelIds(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return slashModelsGate{g} })
	f.eventually("agent model is published", func() bool {
		return len(f.agentRow("gate").GetModels()) == 1
	})
	row := f.agentRow("gate")
	if row.GetOwnProvidersSupported() || len(row.GetOwnProviders()) != 0 ||
		len(row.GetModels()) != 1 || row.GetModels()[0].GetId() != "provider/model/with/slashes" {
		t.Fatalf("agent row %v", row)
	}
	f.reject("invalid", "agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Provider: proto.String("provider"), Show: proto.Bool(false)})
}

func (f *fixture) agentRow(id string) *apppb.Agent {
	f.t.Helper()
	var row *apppb.Agent
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		var err error
		row, err = loadAgent(tx, id)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return row
}
