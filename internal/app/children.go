package app

import (
	"sync"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// childIndex holds the sessions of this Node by the URI of the session
// that started them, as a transaction cannot list sessions.
type childIndex struct {
	mu sync.Mutex
	of map[string]map[string]struct{}
}

// note records session id as started by parent, if any.
func (c *childIndex) note(parent, id string) {
	if parent == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.of == nil {
		c.of = map[string]map[string]struct{}{}
	}
	if c.of[parent] == nil {
		c.of[parent] = map[string]struct{}{}
	}
	c.of[parent][id] = struct{}{}
}

// started are the ids of the sessions parent started.
func (c *childIndex) started(parent string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.of[parent]))
	for id := range c.of[parent] {
		out = append(out, id)
	}
	return out
}

// descendants are the sessions s started, and those they started, that
// still exist, as of tx.
func (a *App) descendants(tx state.Tx, s *apppb.Session) ([]*apppb.Session, error) {
	seen := map[string]bool{s.Id: true}
	queue := []*apppb.Session{s}
	for i := 0; i < len(queue); i++ {
		parent := a.sessionURI(queue[i].Id)
		for _, id := range a.children.started(parent) {
			if seen[id] {
				continue
			}
			c, err := loadSession(tx, id)
			if isNotFound(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			actual, err := a.parentOf(tx, id)
			if err != nil {
				return nil, err
			}
			if actual != parent {
				continue
			}
			c.Parent = actual
			seen[id] = true
			queue = append(queue, c)
		}
	}
	return queue[1:], nil
}

func childDepth(depth uint32) uint32 {
	if depth == ^uint32(0) {
		return depth
	}
	return depth + 1
}

func parentCycle() error {
	return &state.Rejection{Code: "parent_cycle", Message: "the session's parent chain would contain a cycle"}
}

// walkParents validates the entire local chain even after a match. A corrupt
// chain must never grant a session control over another one.
func (a *App) walkParents(tx state.Tx, id, parent, caller string) (bool, error) {
	seen := map[string]bool{id: true}
	found := false
	for parent != "" {
		p, here, err := a.sessionOn(parent)
		if err != nil {
			return false, err
		}
		found = found || p.String() == caller
		if !here {
			return false, invalid("parent must be on this Node")
		}
		id = p.Session.String()
		if seen[id] {
			return false, parentCycle()
		}
		seen[id] = true
		if _, err := loadSession(tx, id); err != nil {
			return false, err
		}
		parent, err = a.parentOf(tx, id)
		if err != nil {
			return false, err
		}
	}
	return found, nil
}

func (a *App) startedBy(tx state.Tx, s *apppb.Session, me string) bool {
	parent, err := a.parentOf(tx, s.Id)
	if err != nil || parent == "" {
		return false
	}
	found, err := a.walkParents(tx, s.Id, parent, me)
	return err == nil && found
}

// The transaction may still roll back. Keep both candidate edges until
// the next move, when the stored parent settles which one committed.
// Readers always verify the edge against their transaction.
func (c *childIndex) move(id, old, parent string) {
	c.mu.Lock()
	for key, ids := range c.of {
		if key != old {
			delete(ids, id)
			if len(ids) == 0 {
				delete(c.of, key)
			}
		}
	}
	c.mu.Unlock()
	c.note(parent, id)
}
