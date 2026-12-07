package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	releaseQuery = "bridge.release"
	// maxBridgeUsers bounds the sessions remembered to have used bridges;
	// beyond it, runs end by their engine's idle timeout.
	maxBridgeUsers = 4096
	// releaseTimeout bounds telling an engine a session is done.
	releaseTimeout = 10 * time.Second
)

// usedEngine is an engine a session's agent used through a bridge.
type usedEngine struct{ node, agent string }

// usedBridge remembers that session asked node's agent through a bridge.
func (a *App) usedBridge(session, node, agent string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.bridgeUsers == nil {
		a.bridgeUsers = map[string]map[usedEngine]struct{}{}
	}
	used := a.bridgeUsers[session]
	if used == nil {
		if len(a.bridgeUsers) >= maxBridgeUsers {
			return
		}
		used = map[usedEngine]struct{}{}
		a.bridgeUsers[session] = used
	}
	used[usedEngine{node, agent}] = struct{}{}
}

// releaseBridges tells the engines session used that it is done with them,
// as its turn was stopped or failed or it was archived; forget also
// removes the keys it was given and the records it keeps.
func (a *App) releaseBridges(session string, forget bool) {
	if forget {
		a.forgetSessionKeys(session)
		if s := a.recordStore(); s != nil {
			s.Drop(session)
		}
	}
	a.mu.Lock()
	used := a.bridgeUsers[session]
	delete(a.bridgeUsers, session)
	a.mu.Unlock()
	if len(used) == 0 {
		return
	}
	at := a.sessionURI(session)
	_, self := a.self()
	for e := range used {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
			defer cancel()
			var err error
			if node, ok := parseNodeID(e.node); ok && node != self && a.Nodes != nil {
				err = a.remoteRelease(ctx, node, e.agent, at)
			} else if eng, ok := as[Engine](a.agent(e.agent)); ok {
				err = eng.Release(ctx, at)
			}
			if err != nil {
				slog.Debug("bridges: release", "agent", e.agent, "err", err)
			}
		}()
	}
}

func (a *App) remoteRelease(ctx context.Context, node keywire.NodeID, agent, session string) error {
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return err
	}
	args, err := proto.Marshal(&apppb.ReleaseBridge{Agent: agent, Session: session})
	if err != nil {
		return err
	}
	_, err = cl.Query(ctx, releaseQuery, args)
	return err
}

// releaser answers "bridge.release" from another Node of the Network for
// one of its own sessions.
type releaser struct{ a *App }

func (q releaser) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !q.a.networkNode(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's Nodes release bridges"}
	}
	m := &apppb.ReleaseBridge{}
	if proto.Unmarshal(args, m) != nil || !validAgentID(m.GetAgent()) || !q.a.sessionOf(peer.Node, m.GetSession()) {
		return nil, invalid("malformed release")
	}
	if e, ok := as[Engine](q.a.agent(m.GetAgent())); ok {
		if err := e.Release(ctx, m.GetSession()); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// sessionOf tells whether s names a session of node, in this Network: a
// Node speaks only for its own sessions.
func (a *App) sessionOf(node keywire.NodeID, s string) bool {
	u, err := uri.Parse(s)
	network, _ := a.self()
	return err == nil && u.Kind == uri.KindSession && u.Node == uri.ID(node) && u.Network == uri.Network(network)
}
