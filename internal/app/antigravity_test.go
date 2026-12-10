package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/agentcatalog"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestAntigravityModeIsSharedAndOnlyDevicesSetIt(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	for _, peer := range []keywire.Peer{{Role: keywire.RoleGuest}, {Role: keywire.RoleOwner}, {}} {
		err := one.srv.Update(one.ctx, func(tx state.Tx) error { return one.app.saveAntigravityMode(tx, peer, true) })
		var rejection *state.Rejection
		if !errors.As(err, &rejection) || rejection.Code != "forbidden" {
			t.Fatalf("peer %v set mode: %v", peer, err)
		}
	}
	for _, peer := range []keywire.Peer{{Role: keywire.RoleMember}, {Role: keywire.RoleOwner, Node: keywire.NodeID{9}}} {
		var rejection *state.Rejection
		if _, err := (antigravitySharer{one.app}).Query(one.ctx, peer, nil); !errors.As(err, &rejection) || rejection.Code != "forbidden" {
			t.Fatalf("peer %v read shared mode: %v", peer, err)
		}
	}
	for _, acp := range []bool{true, false} {
		one.must("agent.configure", &apppb.ConfigureAgent{AntigravityAcp: proto.Bool(acp)})
		deadline := time.Now().Add(4 * time.Second)
		for {
			d := &apppb.Antigravity{}
			if err := proto.Unmarshal(two.rows(antigravity)[antigravityID], d); err != nil {
				t.Fatal(err)
			}
			if d.GetChangedMs() > 0 && d.GetAcp() == acp {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("other Node holds %v", d)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

func TestAntigravityOffersOnlyTheChosenModeAndKeepsExistingSessions(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		g := a.agent("gate")
		a.gens.register(Offered{ID: "agy", Name: "Antigravity", Agent: g}, "")
		a.gens.register(Offered{ID: "agy-acp", Name: "Antigravity", Agent: g}, "")
	})
	f.reject("unavailable", "session.create", &apppb.CreateSession{Id: sid, Agent: "agy", Cwd: t.TempDir()})
	f.must("agent.configure", &apppb.ConfigureAgent{AntigravityAcp: proto.Bool(false)})
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "agy", Cwd: t.TempDir()})
	for _, acp := range []bool{true, false} {
		f.must("agent.configure", &apppb.ConfigureAgent{AntigravityAcp: proto.Bool(acp)})
		deadline := time.Now().Add(4 * time.Second)
		for {
			terminal, chat := &apppb.Agent{}, &apppb.Agent{}
			_ = proto.Unmarshal(f.rows(agents)["agy"], terminal)
			_ = proto.Unmarshal(f.rows(agents)["agy-acp"], chat)
			if terminal.GetNewWorkDisabled() == acp && chat.GetNewWorkDisabled() != acp {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("both modes offered: %v %v", terminal, chat)
			}
			time.Sleep(time.Millisecond)
		}
		description := f.app.startToolDescription()
		if strings.Contains(description, "agy (permission") == acp || strings.Contains(description, "agy-acp (permission") != acp {
			t.Fatalf("tool agents: %s", description)
		}
		disabled := "agy-acp"
		if acp {
			disabled = "agy"
		}
		f.reject("unavailable", "session.create", &apppb.CreateSession{Id: sidB, Agent: disabled, Cwd: t.TempDir()})
	}
	// The terminal session still accepts a turn with ACP selected.
	f.must("agent.configure", &apppb.ConfigureAgent{AntigravityAcp: proto.Bool(true)})
	f.must("session.send", send("continued"))
	f.started("continued")
	f.agent.release <- nil
	f.waitIdle(sid)
	// Create ACP, switch back, and continue it as well.
	f.must("session.create", &apppb.CreateSession{Id: sidB, Agent: "agy-acp", Cwd: t.TempDir()})
	f.must("agent.configure", &apppb.ConfigureAgent{AntigravityAcp: proto.Bool(false)})
	f.must("session.send", &apppb.SendMessage{SessionId: sidB, Text: "ACP continued"})
	f.started("ACP continued")
	f.agent.release <- nil
	f.waitIdle(sidB)
}

func managedAntigravity(t *testing.T, terminal bool) (*fixture, *fakeMachine) {
	return newManagedWith(t, func(m *manager, machine *fakeMachine) {
		m.catalog = append(m.catalog, agentcatalog.Recipe{ID: "agy-acp", Name: "Antigravity", Plugin: "agy-acp", Names: []string{"agy"}, Automatic: true, LocateOnly: true})
		machine.install("agy-acp", "acp-installation", "v1")
		if terminal {
			if err := m.a.srv.Update(context.Background(), func(tx state.Tx) error {
				return putMessage(tx, antigravity, antigravityID, &apppb.Antigravity{ChangedMs: 1})
			}); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestAntigravityACPIsAddedUntilTheNetworkChoosesTerminal(t *testing.T) {
	f, machine := managedAntigravity(t, true)
	f.app.mgr.reconcile(f.ctx)
	if f.app.agent("agy-acp") != nil {
		t.Fatal("ACP was enabled with Terminal chosen")
	}
	machine.mu.Lock()
	for _, q := range machine.queries {
		if q.Agent == "agy-acp" {
			t.Fatal("looked for ACP with Terminal chosen")
		}
	}
	machine.mu.Unlock()
	f, _ = managedAntigravity(t, false)
	deadline := time.Now().Add(4 * time.Second)
	for f.app.agent("agy-acp") == nil {
		if time.Now().After(deadline) {
			t.Fatal("ACP was not enabled by default")
		}
		time.Sleep(time.Millisecond)
	}
	if !f.config("agy-acp").GetEnabled() {
		t.Fatal("ACP needs a manual add")
	}
}

type discoveringGate struct {
	*gate
	calls atomic.Int32
}

func (g *discoveringGate) DiscoverModels(context.Context) error { g.calls.Add(1); return nil }

func TestTerminalModeAndGuestsCannotStartModelDiscovery(t *testing.T) {
	var discover *discoveringGate
	f := newFixtureWith(t, func(g *gate) Agent { discover = &discoveringGate{gate: g}; return discover }, func(a *App) {
		a.gens.register(Offered{ID: "agy-acp", Name: "Antigravity", Agent: discover}, "")
	})
	ask, _ := proto.Marshal(&apppb.DiscoverAgentModels{Agent: "agy-acp"})
	query := modelDiscoverer{f.app}
	f.must("agent.configure", &apppb.ConfigureAgent{AntigravityAcp: proto.Bool(false)})
	for _, peer := range []keywire.Peer{{Role: keywire.RoleGuest}, {Role: keywire.RoleMember}} {
		var rejection *state.Rejection
		if _, err := query.Query(f.ctx, peer, ask); !errors.As(err, &rejection) {
			t.Fatalf("discovery allowed: %v", err)
		}
	}
	if discover.calls.Load() != 0 {
		t.Fatal("discovery ran in Terminal mode")
	}
	f.must("agent.configure", &apppb.ConfigureAgent{AntigravityAcp: proto.Bool(true)})
	if _, err := query.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, ask); err != nil {
		t.Fatal(err)
	}
	if discover.calls.Load() != 1 {
		t.Fatal("picker did not discover models")
	}
}
