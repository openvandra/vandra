package app

import (
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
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
	via := &apppb.TurnVia{Node: p.GetNode(), Agent: p.GetEngine(), Provider: p.GetEngineProvider(), Model: s.GetModel()}
	return via, nameExit(tx, via, p.GetExitId())
}

// nameExit has via name the Exit exit answering it, if any.
func nameExit(tx state.Tx, via *apppb.TurnVia, exit string) error {
	if exit == "" {
		return nil
	}
	via.ExitId = exit
	b, ok, err := tx.Get(exits, exit)
	if err != nil || !ok {
		return err
	}
	e := &apppb.Exit{}
	if err := proto.Unmarshal(b, e); err != nil {
		return err
	}
	via.ExitName = e.GetHost().GetName()
	return nil
}
