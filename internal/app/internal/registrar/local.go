package registrar

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Local is a registrar of one Node: it commits in memory, at once, and is
// always fresh, as a single-Node Network's group is. It stands in until
// the consensus group replaces it.
type Local struct {
	mu      sync.Mutex
	entries map[string]Entry
	// active is each instance's active generation.
	active map[string]string
	total  int
	next   uint64
}

var _ Registrar = (*Local)(nil)

func NewLocal() *Local { return &Local{entries: map[string]Entry{}, active: map[string]string{}} }

func (l *Local) Get(_ context.Context, key string) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok {
		return Entry{Key: key}, nil
	}
	return Entry{Key: key, Revision: e.Revision, Value: slices.Clone(e.Value)}, nil
}

func (l *Local) List(_ context.Context, prefix string) ([]Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Entry
	for k, e := range l.entries {
		if strings.HasPrefix(k, prefix) {
			out = append(out, Entry{Key: k, Revision: e.Revision, Value: slices.Clone(e.Value)})
		}
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}

func (l *Local) Commit(_ context.Context, c Command) (uint64, error) {
	if len(c.Key)+len(c.Value) > MaxEntry {
		return 0, fmt.Errorf("%w: entry %q over %d bytes", ErrFull, c.Key, MaxEntry)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch c.Kind {
	case KindPut:
		if strings.HasPrefix(c.Key, InstancePrefix) || strings.HasPrefix(c.Key, grantPrefix) {
			return 0, ErrReserved
		}
		if l.entries[c.Key].Revision != c.IfRevision {
			return 0, ErrConflict
		}
	case KindInstance:
		if c.Key != InstancePrefix+c.Instance {
			return 0, ErrReserved
		}
		if l.entries[c.Key].Revision != c.IfRevision {
			return 0, ErrConflict
		}
	case KindGrant:
		if c.Generation == "" || l.active[c.Instance] != c.Generation || !strings.HasPrefix(c.Key, GrantPrefix(c.Instance, c.Generation)) {
			return 0, ErrStaleGeneration
		}
		if l.entries[InstancePrefix+c.Instance].Revision != c.IfRevision {
			return 0, ErrStaleInstance
		}
	default:
		return 0, fmt.Errorf("registrar: unknown command %q", c.Kind)
	}
	rev, err := l.write(c.Key, c.Value)
	if err != nil || c.Kind != KindInstance {
		return rev, err
	}
	l.active[c.Instance] = c.Generation
	if c.Generation == "" {
		delete(l.active, c.Instance)
	}
	keep := GrantPrefix(c.Instance, c.Generation)
	for k := range l.entries {
		if strings.HasPrefix(k, grantPrefix+c.Instance+"/") && (c.Generation == "" || !strings.HasPrefix(k, keep)) {
			_, _ = l.write(k, nil)
		}
	}
	return rev, nil
}

func (l *Local) write(key string, value []byte) (uint64, error) {
	old := l.entries[key]
	size := l.total - len(old.Key) - len(old.Value)
	if value == nil {
		delete(l.entries, key)
		l.total = size
		return 0, nil
	}
	if size+len(key)+len(value) > MaxTotal {
		return 0, ErrFull
	}
	l.next++
	l.entries[key] = Entry{Key: key, Revision: l.next, Value: slices.Clone(value)}
	l.total = size + len(key) + len(value)
	return l.next, nil
}

func (l *Local) Fresh() bool { return true }

// StampAge is 0: a single Node is its own group, always current.
func (l *Local) StampAge() (time.Duration, bool) { return 0, true }
