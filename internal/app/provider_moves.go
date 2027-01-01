package app

import (
	"context"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const providerMoves = "provider_moves"
const maxProviderMoves = 256

func loadProviderMoves(tx state.Tx) (*apppb.ProviderMoves, error) {
	b, ok, err := tx.Get(providerMoves, providerMoves)
	m := &apppb.ProviderMoves{Destinations: map[string]string{}}
	if err != nil || !ok {
		return m, err
	}
	if err := proto.Unmarshal(b, m); err != nil {
		return nil, err
	}
	if m.Destinations == nil {
		m.Destinations = map[string]string{}
	}
	return m, nil
}

func movedProvider(tx state.Tx, id string) (string, error) {
	m, err := loadProviderMoves(tx)
	if err != nil {
		return "", err
	}
	if to := m.GetDestinations()[id]; to != "" {
		return to, nil
	}
	return id, nil
}

func forgetProviderMoves(tx state.Tx, id string) error {
	m, err := loadProviderMoves(tx)
	if err != nil {
		return err
	}
	changed := false
	for from, to := range m.GetDestinations() {
		if to == id {
			delete(m.Destinations, from)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return putMessage(tx, providerMoves, providerMoves, m)
}

// moveProvider saves a distinct copy and changes this Node's sessions in
// the same transaction. Aliases point directly to the newest copy.
func (a *App) moveProvider(tx state.Tx, m *apppb.SaveProvider) error {
	from, to := m.GetMovedFrom(), m.GetId()
	if !validID(from) || !validID(to) || from == to {
		return invalid("a provider move needs distinct valid ids")
	}
	moves, err := loadProviderMoves(tx)
	if err != nil {
		return err
	}
	if moves.GetDestinations()[from] == to {
		copy := proto.Clone(m).(*apppb.SaveProvider)
		copy.MovedFrom = ""
		return a.saveProvider(tx, copy)
	}
	old, err := loadProvider(tx, from)
	if err != nil {
		return err
	}
	if isLocalAgentAccount(old.GetKind()) || isLocalAgentAccount(m.GetKind()) || !sharedKind(old.GetKind()) || !sharedKind(m.GetKind()) {
		return invalid("only endpoints and accounts can move")
	}
	if _, err := loadProvider(tx, to); !isNotFound(err) {
		if err != nil {
			return err
		}
		return invalid("the destination provider already exists")
	}
	if r, err := loadRemoved(tx, to); err != nil {
		return err
	} else if r != nil {
		return invalid("the destination provider id was already used")
	}
	if moves.GetDestinations()[from] != "" || moves.GetDestinations()[to] != "" {
		return invalid("the provider id was already moved")
	}
	if len(moves.GetDestinations()) >= maxProviderMoves {
		return invalid("this Node keeps at most 256 provider moves")
	}
	copy := proto.Clone(m).(*apppb.SaveProvider)
	copy.MovedFrom = ""
	if err := a.saveProvider(tx, copy); err != nil {
		return err
	}
	for id, dest := range moves.GetDestinations() {
		if dest == from {
			moves.Destinations[id] = to
		}
	}
	moves.Destinations[from] = to
	if err := putMessage(tx, providerMoves, providerMoves, moves); err != nil {
		return err
	}
	var updateErr error
	err = a.eachEntity(context.Background(), sessions, func(b []byte) {
		if updateErr != nil {
			return
		}
		s := new(apppb.Session)
		if updateErr = proto.Unmarshal(b, s); updateErr != nil {
			return
		}
		dest := moves.GetDestinations()[s.GetProvider()]
		if dest == "" {
			return
		}
		resetCompactModel(s)
		s.Provider = dest
		updateErr = saveSession(tx, s)
	})
	if err != nil {
		return err
	}
	if updateErr != nil {
		return updateErr
	}
	if old.GetLocal() {
		return a.deleteProvider(tx, &apppb.DeleteProvider{Id: from, Expected: &apppb.ProviderRevision{UpdatedMs: old.GetUpdatedMs(), KeyVersion: old.GetKeyVersion()}})
	}
	return nil
}
