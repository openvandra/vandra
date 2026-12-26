package app

import (
	"context"
	"sync"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// acting holds who each transaction under way acts for, by its Tx, while
// a command or a session's tool runs it; any other acts for the Node.
var acting sync.Map

// actAs has tx act for who until the returned func is called.
func actAs(tx state.Tx, who *apppb.EventActor) func() {
	acting.Store(tx, who)
	return func() { acting.Delete(tx) }
}

func actorOf(tx state.Tx) *apppb.EventActor {
	if who, ok := acting.Load(tx); ok {
		return who.(*apppb.EventActor)
	}
	return nodeActor()
}

func nodeActor() *apppb.EventActor {
	return &apppb.EventActor{Who: &apppb.EventActor_Node{Node: true}}
}

func deviceActor(p keywire.Peer) *apppb.EventActor {
	if id, ok := tokenOfKey(p.Key); ok && p.Role == 0 {
		return &apppb.EventActor{Who: &apppb.EventActor_Token{Token: id}}
	}
	if p.Role == keywire.RoleOwner {
		// Another Node: what it delivers names its own actor.
		return nodeActor()
	}
	return &apppb.EventActor{Who: &apppb.EventActor_Device{Device: p.Key.String()}}
}

// sessionEventActor is the session whose URI is session, of any Node.
func sessionEventActor(session string) *apppb.EventActor {
	return &apppb.EventActor{Who: &apppb.EventActor_Session{Session: session}}
}

// acted runs h acting for the device that sent the command.
func acted(h state.CommandHandler) state.CommandHandler {
	return func(ctx context.Context, c state.Call) error {
		defer actAs(c.Tx, deviceActor(c.Peer))()
		return h(withTx(ctx, c.Tx), c)
	}
}

// updateFrom runs fn in a transaction acting for the session whose URI is
// session, as a tool it called.
func (a *App) updateFrom(ctx context.Context, session string, fn func(state.Tx) error) error {
	who := sessionEventActor(session)
	return a.srv.Update(ctx, func(tx state.Tx) error {
		defer actAs(tx, who)()
		return fn(tx)
	})
}
