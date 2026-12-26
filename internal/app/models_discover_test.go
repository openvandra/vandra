package app

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type discoveringCatalog struct {
	*gate
	found    atomic.Bool
	commands atomic.Int32
}

func (g *discoveringCatalog) DiscoverModels(context.Context) error {
	g.found.Store(true)
	return nil
}

func (g *discoveringCatalog) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	if !g.found.Load() {
		return nil, nil, ErrSignedOut
	}
	return &apppb.AgentAccount{Label: "sample"}, nil, nil
}

func (g *discoveringCatalog) Commands(context.Context) ([]*apppb.Command, error) {
	g.commands.Add(1)
	return nil, nil
}

func (g *discoveringCatalog) Models(context.Context) ([]*apppb.Model, error) {
	if !g.found.Load() {
		return nil, nil
	}
	return []*apppb.Model{{Id: "sample"}}, nil
}

func TestModelDiscoveryRefreshesTheFirstAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &discoveringCatalog{gate: &gate{}}
		ctx, cancel := context.WithCancel(context.Background())
		a := New(Offered{ID: "gate", Name: "Gate", Agent: g})
		srv := openState(a, memStore())
		defer func() { _ = srv.Close() }()
		defer func() { cancel(); a.turns.Wait() }()
		if err := a.publishAgents(ctx); err != nil {
			t.Fatal(err)
		}
		a.startGeneration(ctx, a.gens.currentOf("gate"))
		a.turns.Go(func() { a.accountsLoop(ctx) })
		read := func() *apppb.Agent {
			t.Helper()
			synctest.Wait()
			row := &apppb.Agent{}
			if err := proto.Unmarshal(readAgentCommands(t, a, 0).Rows[0].Data, row); err != nil {
				t.Fatal(err)
			}
			return row
		}
		if row := read(); row.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT {
			t.Fatalf("before discovery: %v", row)
		}
		ask, _ := proto.Marshal(&apppb.DiscoverAgentModels{Agent: "gate"})
		open := func() {
			t.Helper()
			if _, err := (modelDiscoverer{a}).Query(ctx, keywire.Peer{Role: keywire.RoleMember}, ask); err != nil {
				t.Fatal(err)
			}
		}
		open()
		if row := read(); row.GetState() != apppb.AgentState_AGENT_STATE_READY || row.GetAccount().GetLabel() != "sample" || len(row.GetModels()) != 1 {
			t.Fatalf("after discovery: %v", row)
		}
		calls := g.commands.Load()
		open()
		synctest.Wait()
		if g.commands.Load() != calls {
			t.Fatal("reopening the picker started another command probe")
		}
	})
}
