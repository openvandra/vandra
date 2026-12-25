package app

import (
	"context"
	"log/slog"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	releaseQuery = "bridge.release"
	// maxBridgeUsers bounds the sessions remembered to have used bridges;
	// beyond it, their runs are not told when to end, and end only as
	// their engines make room for others.
	maxBridgeUsers = 4096
	// releaseTimeout bounds telling an engine a session is done.
	releaseTimeout = 10 * time.Second
)

// usedEngine is an engine a session's agent used through a bridge.
type usedEngine struct{ node, agent string }

// Overlapping calls can share a target. Only a delivered Stop replaces
// the last successful Node.
type bridgeUse struct {
	engines  map[usedEngine]struct{}
	answered keywire.NodeID
	pending  map[keywire.NodeID]int
}

// usedBridge remembers that session asked node's agent through a bridge.
func (a *App) usedBridge(session, node, agent string, target keywire.NodeID) *bridgeUse {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.bridgeUsers == nil {
		a.bridgeUsers = map[string]*bridgeUse{}
	}
	used := a.bridgeUsers[session]
	if used == nil {
		if len(a.bridgeUsers) >= maxBridgeUsers {
			return nil
		}
		used = &bridgeUse{engines: map[usedEngine]struct{}{}}
		a.bridgeUsers[session] = used
	}
	used.engines[usedEngine{node, agent}] = struct{}{}
	if target != (keywire.NodeID{}) {
		if used.pending == nil {
			used.pending = make(map[keywire.NodeID]int)
		}
		if used.pending[target] == 0 && len(used.pending) >= maxCachedNodes {
			return nil
		}
		used.pending[target]++
	}
	return used
}

func (a *App) finishBridge(use *bridgeUse, target keywire.NodeID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if use.pending[target] <= 1 {
		delete(use.pending, target)
	} else {
		use.pending[target]--
	}
}

func (a *App) deliverBridgeStop(ctx context.Context, session string, use *bridgeUse, target keywire.NodeID, event *apppb.BridgeEvent, send func(*apppb.BridgeEvent) error) error {
	if target != (keywire.NodeID{}) {
		a.renewAnswerOffer(ctx, session, use, target)
	}
	err := send(event)
	if err == nil && ctx.Err() == nil {
		a.mu.Lock()
		if a.bridgeUsers[session] == use {
			use.answered = target
		}
		a.mu.Unlock()
	}
	return err
}

// releaseBridges tells the engines session used that a turn of it was
// stopped or failed, ending the runs it left answering or waiting on
// calls; or, where forget, that it was archived, ending them all, and
// removes the keys it was given.
func (a *App) releaseBridges(session string, forget bool) {
	if forget {
		a.forgetSessionKeys(session)
	}
	a.mu.Lock()
	used := a.bridgeUsers[session]
	delete(a.bridgeUsers, session)
	a.mu.Unlock()
	if used == nil {
		return
	}
	at := a.sessionURI(session)
	_, self := a.self()
	for e := range used.engines {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
			defer cancel()
			var err error
			if node, ok := parseNodeID(e.node); ok && node != self && a.Nodes != nil {
				err = a.remoteRelease(ctx, node, e.agent, at, forget)
			} else if eng, ok := as[Engine](a.agent(e.agent)); ok {
				err = eng.Release(ctx, at, forget)
			}
			if err != nil {
				slog.Debug("bridges: release", "agent", e.agent)
			}
		}()
	}
}

func (a *App) remoteRelease(ctx context.Context, node keywire.NodeID, agent, session string, ended bool) error {
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return err
	}
	args, err := proto.Marshal(&apppb.ReleaseBridge{Agent: agent, Session: session, Ended: ended})
	if err != nil {
		return err
	}
	return cl.Command(ctx, [16]byte(uri.NewID()), releaseQuery, args)
}

// releaser answers "bridge.release" from another Node of the Network for
// one of its own sessions.
type releaser struct{ a *App }

func (q releaser) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.ReleaseBridge{}
	if proto.Unmarshal(args, m) != nil || !validAgentID(m.GetAgent()) || !q.a.sessionOf(peer.Node, m.GetSession()) {
		return nil, invalid("malformed release")
	}
	if e, ok := as[Engine](q.a.agent(m.GetAgent())); ok {
		if err := e.Release(ctx, m.GetSession(), m.GetEnded()); err != nil {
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
