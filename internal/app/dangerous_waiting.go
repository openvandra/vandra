package app

import (
	"maps"
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) waitingRequests(id string) (*turn, []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.active[id]
	if t == nil {
		return nil, nil
	}
	return t, slices.Sorted(maps.Keys(t.waiting))
}

// approveWaiting answers, as Dangerous answers a new one, each permission
// request session id's turn is waiting on: for a session just put at
// Dangerous. The turn's Ask takes the answer as a person's.
func (a *App) approveWaiting(tx state.Tx, id string) error {
	t, ids := a.waitingRequests(id)
	for _, rid := range ids {
		r, ok, err := loadRequest(tx, rid)
		if err != nil {
			return err
		}
		if !ok || r.GetAnswer() != nil {
			continue
		}
		s, option, err := approvable(tx, id, t, r)
		if err != nil {
			return err
		}
		if option == nil {
			continue
		}
		r.Answer = &apppb.Answer{OptionId: option.GetId()}
		b, err := proto.Marshal(r)
		if err != nil {
			return err
		}
		if err := tx.Put(requests, rid, b); err != nil {
			return err
		}
		if err := a.approved(tx, s, t, r, option); err != nil {
			return err
		}
	}
	return nil
}
