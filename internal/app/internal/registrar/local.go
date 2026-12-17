package registrar

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Local is a registrar of one Node: it commits in memory, at once, and is
// always fresh, as a single-Node Network's group is. It stands in until
// the consensus group replaces it.
type Local struct {
	mu      sync.Mutex
	entries map[string]Entry
	total   int
	next    uint64
}

var _ Registrar = (*Local)(nil)

func NewLocal() *Local { return &Local{entries: map[string]Entry{}} }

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

func (l *Local) Commit(_ context.Context, key string, ifRevision uint64, value []byte) (uint64, error) {
	if len(key)+len(value) > MaxEntry {
		return 0, fmt.Errorf("%w: entry %q over %d bytes", ErrFull, key, MaxEntry)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	old := l.entries[key]
	if old.Revision != ifRevision {
		return 0, ErrConflict
	}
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
