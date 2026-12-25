package app

import (
	"fmt"
	"slices"
	"sync"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// SessionLimits applies to sessions hosted by this Node. Zero selects host capacity.
type SessionLimits struct {
	MaxChildren uint
	MaxActive   uint
}

func (a *App) childSlot(tx state.Tx, parent, id string) error {
	if parent == "" {
		return nil
	}
	limit := a.capacity().MaxChildren
	var listed uint
	for _, other := range a.children.started(parent) {
		if other == id {
			continue
		}
		s, err := loadSession(tx, other)
		if isNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		actual, err := a.parentOf(tx, other)
		if err != nil {
			return err
		}
		if actual == parent && !s.Unlisted {
			listed++
			if listed >= limit {
				return &state.Rejection{Code: "child_limit", Message: fmt.Sprintf("this parent already has the maximum number of listed direct children on this Node (%d)", limit)}
			}
		}
	}
	return nil
}

func (a *App) relist(tx state.Tx, s *apppb.Session) error {
	if s.Unlisted {
		parent, err := a.parentOf(tx, s.Id)
		if err != nil {
			return err
		}
		if err := a.childSlot(tx, parent, s.Id); err != nil {
			return err
		}
		s.Unlisted = false
	}
	return nil
}

// Updates are serialized. Keep only candidate IDs and recheck the transaction
// before refusing, so neither completed turns nor rolled-back starts leak slots.
// A true entry reserves the gap between a local agent's create and first ask.
type sessionSlots struct {
	memory uint64
	mu     sync.Mutex
	ids    map[string]bool
}

func (slots *sessionSlots) posted(id string) {
	slots.mu.Lock()
	defer slots.mu.Unlock()
	if slots.ids[id] {
		slots.ids[id] = false
	}
}

func occupiesSlot(tx state.Tx, s *apppb.Session) (bool, error) {
	q, err := loadQueue(tx, s.Id)
	if err != nil {
		return false, err
	}
	return !q.index.WaitingForMemory && (sessionRunning(s.State) || q.occupiesSlot()), nil
}

func (q *sessionQueue) occupiesSlot() bool {
	if q.index.WaitingForMemory {
		return false
	}
	if q.starting() != nil {
		return true
	}
	if q.index.WaitingForSlot || q.index.Paused {
		return false
	}
	if nextFlowStep(q.index.Flow).GetPauseBefore() {
		return slices.ContainsFunc(q.index.Order, func(id int64) bool { return !q.flowEntry(id) })
	}
	return len(q.index.Order) > 0
}

// writeIn takes s back to the lists for the person writing in it on a
// device, as they see it; anyone else is refused an archived session.
func (a *App) writeIn(tx state.Tx, s *apppb.Session, person bool) error {
	if person {
		return a.relist(tx, s)
	}
	return refuseArchived(s)
}

// admitSession admits a turn of s, refusing one of s archived: nothing
// starts it, its agent's own wake included, until the person lists it
// again (writeIn, unarchive, a run of its queue on a device).
func (a *App) admitSession(tx state.Tx, s *apppb.Session) error {
	if err := refuseArchived(s); err != nil {
		return err
	}
	return a.activeSlot(tx, s.Id, false)
}

func (a *App) activeSlot(tx state.Tx, id string, reserve bool) error {
	slots := &a.slots
	slots.mu.Lock()
	defer slots.mu.Unlock()
	if slots.ids[id] {
		return nil
	}
	limit := a.capacity().MaxActive
	if uint(len(slots.ids)) >= limit {
		for other, pending := range slots.ids {
			if pending {
				continue
			}
			s, err := loadSession(tx, other)
			if isNotFound(err) {
				delete(slots.ids, other)
				continue
			}
			if err != nil {
				return err
			}
			active, err := occupiesSlot(tx, s)
			if err != nil {
				return err
			}
			if !active {
				delete(slots.ids, other)
			}
		}
		if _, ok := slots.ids[id]; !ok && uint(len(slots.ids)) >= limit {
			return &state.Rejection{Code: "node_active_limit", Message: fmt.Sprintf("this Node has reached its active session limit (%d)", limit)}
		}
	}
	slots.ids[id] = reserve
	return nil
}
