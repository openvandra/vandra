package app

import (
	"cmp"
	"fmt"
	"sync"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

const (
	DefaultMaxChildren = 16
	DefaultMaxActive   = 32
)

// SessionLimits applies to sessions hosted by this Node. Zero selects the default.
type SessionLimits struct {
	MaxChildren uint
	MaxActive   uint
}

func (a *App) childSlot(tx state.Tx, parent, id string) error {
	if parent == "" {
		return nil
	}
	limit := cmp.Or(a.SessionLimits.MaxChildren, DefaultMaxChildren)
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
	mu  sync.Mutex
	ids map[string]bool
}

func (slots *sessionSlots) posted(id string) {
	slots.mu.Lock()
	defer slots.mu.Unlock()
	if slots.ids[id] {
		slots.ids[id] = false
	}
}

func occupiesSlot(tx state.Tx, s *apppb.Session) (bool, error) {
	if sessionRunning(s.State) {
		return true, nil
	}
	q, err := loadQueue(tx, s.Id)
	if err != nil {
		return false, err
	}
	return q.occupiesSlot(), nil
}

func (q *sessionQueue) occupiesSlot() bool {
	return q.starting() != nil || !q.index.WaitingForSlot && !q.index.Paused && len(q.index.Order) > 0
}

func (a *App) admitSession(tx state.Tx, s *apppb.Session) error {
	if err := a.relist(tx, s); err != nil {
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
	limit := cmp.Or(a.SessionLimits.MaxActive, DefaultMaxActive)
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
