package app

import (
	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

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
