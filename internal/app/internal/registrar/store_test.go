package registrar

import (
	"context"
	"errors"
	"testing"
)

// memStore keeps entries as a Node's state would, failing when told to.
type memStore struct {
	kept map[string]Entry
	fail error
}

func (m *memStore) Save(changed []Entry, _ map[string][]byte) error {
	if m.fail != nil {
		return m.fail
	}
	for _, e := range changed {
		if e.Value == nil {
			delete(m.kept, e.Key)
		} else {
			m.kept[e.Key] = e
		}
	}
	return nil
}

func (m *memStore) entries() []Entry {
	var out []Entry
	for _, e := range m.kept {
		out = append(out, e)
	}
	return out
}

func TestLocalKeepsWhatItCommitsAcrossARestart(t *testing.T) {
	ctx := context.Background()
	store := &memStore{kept: map[string]Entry{}}
	l, err := NewLocalFrom(nil, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	inst := Command{Kind: KindInstance, Key: InstancePrefix + "p", Instance: "p", Generation: "g1", Value: []byte(`{"id":"p","generation":"g1"}`)}
	irev, err := l.Commit(ctx, inst)
	if err != nil {
		t.Fatal(err)
	}
	grant := Command{Kind: KindGrant, Key: GrantPrefix("p", "g1") + "x", Instance: "p", Generation: "g1", IfRevision: irev, Value: []byte("1")}
	if _, err := l.Commit(ctx, grant); err != nil {
		t.Fatal(err)
	}
	// A commit the store cannot keep is undone, never answered.
	store.fail = errors.New("disk full")
	if _, err := l.Commit(ctx, put("lost", Revision{}, "v")); err == nil {
		t.Fatal("commit answered though not kept")
	}
	if e, _ := l.Get(ctx, "lost"); e.Revision != (Revision{}) {
		t.Errorf("unkept commit stayed: %+v", e)
	}
	store.fail = nil

	back, err := NewLocalFrom(store.entries(), store, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if e, _ := back.Get(ctx, GrantPrefix("p", "g1")+"x"); string(e.Value) != "1" {
		t.Errorf("grant after restart: %+v", e)
	}
	// The active generation is known again: a grant of another is refused.
	other := grant
	other.Key, other.Generation = GrantPrefix("p", "g2")+"x", "g2"
	if _, err := back.Commit(ctx, other); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("grant of an ended generation after restart: %v", err)
	}
	if _, err := back.Commit(ctx, put("next", Revision{}, "v")); err != nil {
		t.Fatal(err)
	}
	if e, _ := back.Get(ctx, "next"); e.Revision.Index <= irev.Index {
		t.Errorf("revisions restarted: %v after %v", e.Revision, irev)
	}

	crowded, _ := NewLocalFrom(store.entries(), store, func() bool { return false })
	if crowded.Fresh() {
		t.Error("fresh with other Nodes in the Network")
	}
	if _, ok := crowded.StampAge(); ok {
		t.Error("holds a stamp with other Nodes in the Network")
	}
}
