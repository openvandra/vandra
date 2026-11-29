package app

import (
	"context"
	"errors"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// fakeManager counts the commands that reach it.
type fakeManager struct{ calls int }

func (m *fakeManager) Add(state.Tx, Origin, *apppb.AddAgent) error             { return m.call() }
func (m *fakeManager) Configure(state.Tx, Origin, *apppb.ConfigureAgent) error { return m.call() }
func (m *fakeManager) Remove(state.Tx, Origin, *apppb.RemoveAgent) error       { return m.call() }
func (m *fakeManager) Refresh(state.Tx, Origin, *apppb.RefreshAgents) error    { return m.call() }
func (m *fakeManager) Install(state.Tx, Origin, *apppb.InstallAgent) error     { return m.call() }
func (m *fakeManager) Update(state.Tx, Origin, *apppb.UpdateAgent) error       { return m.call() }
func (m *fakeManager) Cancel(state.Tx, Origin, *apppb.CancelAgentOperation) error {
	return m.call()
}
func (m *fakeManager) SignIn(context.Context, Origin, *apppb.AgentSignIn, func(*apppb.AgentSignInEvent) error) error {
	return m.call()
}
func (m *fakeManager) call() error { m.calls++; return nil }

const opID = "aaaaaaaaaaaaaaaaaaaaaaaaaa"

var manageRequests = map[string]proto.Message{
	"agent.add":              &apppb.AddAgent{Id: "codex", Source: &apppb.AddAgent_Recipe{Recipe: "codex"}},
	"agent.configure":        &apppb.ConfigureAgent{Id: "codex", ExpectedRevision: 1},
	"agent.remove":           &apppb.RemoveAgent{Id: "codex", ExpectedRevision: 1},
	"agent.refresh":          &apppb.RefreshAgents{},
	"agent.install":          &apppb.InstallAgent{OperationId: opID, Agent: "codex", Method: apppb.InstallMethod_INSTALL_METHOD_NPM, UserPrefix: true},
	"agent.update":           &apppb.UpdateAgent{OperationId: opID, Agent: "codex", Installation: "0123456789abcdef"},
	"agent.operation.cancel": &apppb.CancelAgentOperation{Id: opID},
}

func (f *fixture) manage(name string, peer keywire.Peer, m proto.Message) error {
	b, err := proto.Marshal(m)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.srv.Update(f.ctx, func(tx state.Tx) error {
		return f.app.commands()[name](f.ctx, state.Call{Tx: tx, Peer: peer, Payload: b})
	})
}

func TestOnlyMemberDevicesManageAgents(t *testing.T) {
	mgr := &fakeManager{}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.manager = mgr })
	refused := map[string]keywire.Peer{
		"guest": {Role: keywire.RoleGuest, Key: keywire.Key{2}, Guest: &keywire.GuestPeer{}},
		// Another Node, as for a request it forwards for its sessions.
		"node": {Role: keywire.RoleOwner, Key: keywire.Key{3}, Node: keywire.NodeID{3}},
		// An agent's tool reaches a handler with no peer.
		"agent tool": {},
	}
	for name, m := range manageRequests {
		for who, peer := range refused {
			var rej *state.Rejection
			if err := f.manage(name, peer, m); !errors.As(err, &rej) || rej.Code != "forbidden" {
				t.Fatalf("%s by %s: %v", name, who, err)
			}
		}
		if err := f.manage(name, member, m); err != nil {
			t.Fatalf("%s by a member: %v", name, err)
		}
	}
	if mgr.calls != len(manageRequests) {
		t.Fatalf("%d commands reached the manager, want those of members alone", mgr.calls)
	}
	for who, peer := range refused {
		var rej *state.Rejection
		if err := f.app.signIn(f.ctx, peer, nil, nil); !errors.As(err, &rej) || rej.Code != "forbidden" {
			t.Fatalf("sign-in by %s: %v", who, err)
		}
	}
	for _, o := range []Origin{{Kind: OriginAgent, Session: "vandra://x"}, {Kind: OriginSelf}, {Kind: OriginDevice}} {
		if mayManageAgents(o) == nil {
			t.Fatalf("%+v may manage agents", o)
		}
	}
}

func TestCustomAgentsAreBounded(t *testing.T) {
	mgr := &fakeManager{}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.manager = mgr })
	for _, c := range []*apppb.CustomAgent{
		{},
		{Executable: "agent", Args: make([]string, maxAgentArgs+1)},
		{Executable: "agent", Args: []string{string(make([]byte, maxAgentArg+1))}},
	} {
		var rej *state.Rejection
		err := f.manage("agent.add", member, &apppb.AddAgent{Id: "mine", Source: &apppb.AddAgent_Custom{Custom: c}})
		if !errors.As(err, &rej) || rej.Code != "invalid" {
			t.Fatalf("custom agent with %d args: %v", len(c.GetArgs()), err)
		}
	}
	if mgr.calls != 0 {
		t.Fatal("an unbounded custom agent reached the manager")
	}
}
