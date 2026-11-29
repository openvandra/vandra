package app

import (
	"sync"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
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
	var out []*apppb.Session
	next := []*apppb.Session{s}
	for range maxDepth {
		var found []*apppb.Session
		for _, p := range next {
			for _, id := range a.children.started(a.sessionURI(p.GetId())) {
				c, err := loadSession(tx, id)
				if isNotFound(err) {
					continue
				}
				if err != nil {
					return nil, err
				}
				found = append(found, c)
			}
		}
		out, next = append(out, found...), found
	}
	return out, nil
}
