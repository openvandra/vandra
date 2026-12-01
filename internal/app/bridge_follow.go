package app

import (
	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// A session bridged to another Node sends its model requests from there,
// as when a key is kept to that Node alone. The sessions it starts on this
// Node go through a bridge to the same Node, so that none of them sends
// its requests from this one, and an agent does not move them off it; its
// agent's own subagents already go through it, in its process.

// bridgedTo is the node id of the Node that provider, a bridge, answers
// on; empty for any other provider, or none.
func bridgedTo(tx state.Tx, provider string) (string, error) {
	if provider == "" {
		return "", nil
	}
	p, err := loadProvider(tx, provider)
	if isNotFound(err) {
		return "", nil
	}
	if err != nil || p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
		return "", err
	}
	return p.GetNode(), nil
}

// followsBridge refuses session s, started by c, unless it goes through a
// bridge to the Node c's does, if c's goes through one.
func (a *App) followsBridge(tx state.Tx, c starter, s *apppb.Session) error {
	if c.bridge == "" {
		return nil
	}
	if node, err := bridgedTo(tx, s.GetProvider()); err != nil || node == c.bridge {
		return err
	}
	return &state.Rejection{Code: "forbidden", Message: "this session's model requests leave from " + a.nodeName(mustNodeID(c.bridge)) +
		", through its bridge: the sessions it starts here go through a bridge to that Node too"}
}

// staysBridged refuses an agent moving session s to provider, if s goes
// through a bridge and provider not through one to the same Node: only
// the user moves a session's requests off that Node.
func (a *App) staysBridged(tx state.Tx, s *apppb.Session, provider string) error {
	was, err := bridgedTo(tx, s.GetProvider())
	if err != nil || was == "" {
		return err
	}
	if now, err := bridgedTo(tx, provider); err != nil || now == was {
		return err
	}
	return &state.Rejection{Code: "forbidden", Message: "the session's model requests leave from " + a.nodeName(mustNodeID(was)) +
		", through its bridge: only the user moves them off that Node"}
}

func mustNodeID(s string) keywire.NodeID {
	id, _ := parseNodeID(s)
	return id
}
