package app

import (
	"maps"
	"slices"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// approveWaiting answers, as Dangerous answers a new one, each permission
// request session id's turn is waiting on: for a session just put at
// Dangerous. The turn's Ask takes the answer as a person's.
func (a *App) approveWaiting(tx state.Tx, id string) error {
	a.mu.Lock()
	t := a.active[id]
	var ids []string
	if t != nil {
		ids = slices.Sorted(maps.Keys(t.waiting))
	}
	a.mu.Unlock()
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
