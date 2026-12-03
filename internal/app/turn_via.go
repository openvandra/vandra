package app

import (
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// viaOf is where a turn of s starting now sends its model requests, as
// its provider says: nil from this Node's agent.
func viaOf(tx state.Tx, s *apppb.Session) (*apppb.TurnVia, error) {
	if s.GetProvider() == "" {
		return nil, nil
	}
	p, err := loadProvider(tx, s.GetProvider())
	if isNotFound(err) || err == nil && p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &apppb.TurnVia{Node: p.GetNode(), Agent: p.GetEngine(), Provider: p.GetEngineProvider(), Model: s.GetModel()}, nil
}
