package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
)

type exitAdapter struct{ a *App }

func (a *App) exitServer() exit.Server {
	b := exitAdapter{a}
	return exit.Server{Grants: b, Engines: b, Providers: b, Limits: b, Catalog: b, Windows: &a.engineWindows, Answers: &a.exitAnswers}
}
func (b exitAdapter) Peer(peer keywire.Peer) error {
	if peer.Role == keywire.RoleGuest {
		return forbidden()
	}
	if !b.a.networkNode(peer) {
		return &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes bridge turns"}
	}
	return nil
}
func (b exitAdapter) Open(peer keywire.Peer, o *apppb.EngineOpen) error {
	if peer.Role == keywire.RoleGuest {
		return forbidden()
	}
	if !validAgentID(o.GetAgent()) || o.GetProvider() != "" && !validID(o.GetProvider()) || o.GetSession() != "" && !b.a.sessionOf(peer.Node, o.GetSession()) {
		return invalid("malformed bridge")
	}
	return nil
}
func (b exitAdapter) Use(ctx context.Context, agent, id string) error {
	return b.a.update(ctx, func(tx state.Tx) error {
		if err := mayUse(tx, agent, apppb.AgentUse_AGENT_USE_BRIDGE); err != nil {
			return err
		}
		return mayRunOwn(tx, agent, id)
	})
}
func (b exitAdapter) Engine(agent string) bridge.Engine {
	e, _ := as[Engine](b.a.agent(agent))
	return e
}
func (a *App) engine(ctx context.Context, agent, id string) (Engine, *Provider, error) {
	return a.exitServer().Resolve(ctx, agent, id)
}
func (a *App) engines(ctx context.Context) *apppb.Engines { return a.exitServer().List(ctx) }
func (a *App) serveRemoteBridge(ctx context.Context, p keywire.Peer, head []byte, ch state.Channel) error {
	return a.exitServer().ServeRemote(ctx, p, head, ch)
}
func (a *App) resumeRemoteBridge(ctx context.Context, p keywire.Peer, head []byte, ch state.Channel) error {
	return a.exitServer().ServeResume(ctx, p, head, ch)
}

type engineLister struct{ a *App }

func (q engineLister) Query(ctx context.Context, p keywire.Peer, args []byte) ([]byte, error) {
	return (exit.Lister{Server: q.a.exitServer()}).Query(ctx, p, args)
}

func (b exitAdapter) Begin(ctx context.Context, _ keywire.Peer, _ *apppb.EngineOpen) (context.Context, func(*apppb.BridgeUsage) bool, error) {
	return ctx, func(*apppb.BridgeUsage) bool { return true }, nil
}
