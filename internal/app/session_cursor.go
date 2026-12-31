package app

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

type sessionRank struct {
	id     string
	active int64
}

type sessionCursor struct {
	key, token      string
	until           time.Time
	local           []sessionRank
	nodes           []sessionSource
	unreachable     []string
	scope           *apppb.TokenScope
	filter          [32]byte
	includeArchived bool
	archived        bool
	truncated       bool
}

type sessionSource struct {
	node      keywire.NodeID
	cursor    string
	rows      []*apppb.ListedSession
	more      bool
	truncated bool
}

func position(key string, offset int) string {
	return key + ":" + strconv.Itoa(offset)
}

func splitPosition(cursor string) (string, int, error) {
	key, n, _ := strings.Cut(cursor, ":")
	offset, err := strconv.Atoi(n)
	if err != nil || offset < 0 || key == "" {
		return "", 0, invalid("invalid session position")
	}
	return key, offset, nil
}

// A snapshot is immutable. Merged snapshots retain positions, never remote rows.
type sessionCursors struct {
	mu      sync.Mutex
	entries [64]sessionCursor
	timers  [64]*time.Timer
}

func (c *sessionCursors) save(s sessionCursor) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	slot, oldest, own, count := -1, 0, -1, 0
	for i, e := range c.entries {
		if !now.Before(e.until) {
			c.entries[i] = sessionCursor{}
			slot = i
			continue
		}
		if e.until.Before(c.entries[oldest].until) {
			oldest = i
		}
		if e.token == s.token {
			count++
			if own < 0 || e.until.Before(c.entries[own].until) {
				own = i
			}
		}
	}
	if count >= 8 {
		slot = own
	} else if slot < 0 {
		slot = oldest
	}
	s.key = uri.NewID().String()
	s.until = now.Add(10 * time.Minute)
	c.entries[slot] = s
	// Clear idle entries too, without retaining evicted snapshots in timers.
	key := s.key
	if c.timers[slot] != nil {
		c.timers[slot].Stop()
	}
	c.timers[slot] = time.AfterFunc(time.Until(s.until), func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.entries[slot].key == key {
			c.entries[slot] = sessionCursor{}
		}
	})
	return s.key
}

func (c *sessionCursors) resume(key, token string) (sessionCursor, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.entries {
		if s.key == key && s.token == token && time.Now().Before(s.until) {
			s.nodes = slices.Clone(s.nodes)
			s.unreachable = slices.Clone(s.unreachable)
			return s, nil
		}
	}
	return sessionCursor{}, invalid("invalid or expired session cursor")
}
