package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
)

func TestAProviderStandsInForAnOwnConfigurationTurnedOff(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	f.must("provider.save", endpoint("relay-model"))
	agent := f.session(sidA).GetAgent()
	f.must("agent.own", &apppb.SetOwnConfiguration{Agent: agent, Off: true})
	f.reject("unavailable", "agent.own", &apppb.SetOwnConfiguration{Agent: "elsewhere", Off: true})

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
	f.must("session.model", &apppb.SetModel{SessionId: sidB, Provider: pid, Model: "relay-model"})
	f.reject("invalid", "session.model", &apppb.SetModel{SessionId: sidB})
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: agent, Id: "cccccccccccccccccccccccccc", Title: "c", Cwd: t.TempDir()})
	f.send(sidA, "again")
	f.waitIdle(sidA)
	if s := f.session(sidA); s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || s.GetProvider() != pid || s.GetModel() != "relay-model" {
		t.Fatalf("no provider stood in: %v, provider %q model %q", s.GetLastTurn(), s.GetProvider(), s.GetModel())
	}

	// A session it starts runs through the provider last used; one asking
	// for the own configuration is refused.
	f.send(sidB, `call session_start {"prompt":"go","provider":"own"}`)
	f.waitIdle(sidB)
	if said := f.said(sidB); !strings.Contains(said, "is off") {
		t.Fatalf("B said %q", said)
	}
	f.must("session.model", &apppb.SetModel{SessionId: sidB, Provider: pid, Model: "relay-model"})
	got := f.call(sidB, "session_start", map[string]any{"prompt": "go", "agent": agent, "wait_seconds": 4})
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
	f.reject("invalid", "session.model", &apppb.SetModel{SessionId: sidB})
	for deadline := time.Now().Add(4 * time.Second); !f.agentRow(agent).GetOwnOff(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("on again after a restart: %v", f.agentRow(agent))
		}
	}

	f.must("agent.own", &apppb.SetOwnConfiguration{Agent: agent})
	f.must("session.model", &apppb.SetModel{SessionId: sidA})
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
