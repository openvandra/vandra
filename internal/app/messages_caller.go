package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
)

// starter is the session that starts, stops or changes another: one of
// this Node's, or one of another Node's of the Network, which says for it
// how deep it was started and how risky its level is.
type starter struct {
	uri   string
	depth uint32
	limit apppb.PermissionRisk
	agent string
	// cwd is its directory, if it is on this Node.
	cwd string
	// provider, model and effort are what its turns use, if it is on this
	// Node.
	provider, model, effort string
	// bridge is the node id of the Node its turns are bridged to, if its
	// provider is a bridge: the sessions it starts go through there too.
	bridge string
	// approved says the user let it stop or change a session it did not
	// start.
	approved bool
}

// callerOf is session of this Node as a starter.
func (a *App) callerOf(ctx context.Context, session string) (starter, error) {
	var c starter
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err != nil {
			return err
		}
		agent := a.agent(s.GetAgent())
		if agent == nil {
			return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
		}
		c = starter{uri: a.sessionURI(session), depth: s.GetDepth(), limit: risk(agent, s.GetPermission()), agent: s.GetAgent(), cwd: s.GetCwd(), provider: s.GetProvider(), model: s.GetModel(), effort: s.GetEffort()}
		c.bridge, err = bridgedTo(tx, s.GetProvider())
		return err
	})
	return c, err
}

// nodeNamed is the Node of the Network named name, or with id name: this
// one if name is empty or "this Node".
func (a *App) nodeNamed(name string) (keywire.NodeID, error) {
	_, self := a.self()
	if name == "" || strings.EqualFold(name, "this Node") || name == self.String() {
		return self, nil
	}
	if a.Nodes == nil {
		return self, invalid("this Node reaches no other: omit node")
	}
	var names []string
	for _, n := range a.Nodes.Others() {
		if strings.EqualFold(n.Name, name) || n.ID.String() == name {
			return n.ID, nil
		}
		names = append(names, n.Name)
	}
	slices.Sort(names)
	return self, invalid("no Node " + name + " in the Network; there are this Node, " + strings.Join(names, ", "))
}

// asRefusal is err as a tool says it: a rejection is not to be retried.
func asRefusal(err error) error {
	var rej *state.Rejection
	if errors.As(err, &rej) {
		return refused(rej.Code, rej.Message)
	}
	return err
}

// sessionOn reads u as a session in this Network, on this Node or not.
func (a *App) sessionOn(u string) (uri.URI, bool, error) {
	p, err := a.parseIn(u, uri.KindSession)
	if err != nil {
		return p, false, err
	}
	return p, a.local(p), nil
}
