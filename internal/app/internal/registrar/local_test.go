package registrar

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func put(key string, rev Revision, v string) Command {
	return Command{Kind: KindPut, Key: key, IfRevision: rev, Value: []byte(v)}
}

func TestLocalRefusesStaleWritesAndKeepsItsBounds(t *testing.T) {
	ctx := context.Background()
	l := NewLocal()
	rev, err := l.Commit(ctx, put("a", Revision{}, "1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Commit(ctx, put("a", Revision{}, "2")); !errors.Is(err, ErrConflict) {
		t.Errorf("write that did not see the entry: %v", err)
	}
	if _, err := l.Commit(ctx, put("a", rev, "3")); err != nil {
		t.Fatal(err)
	}
	if e, _ := l.Get(ctx, "a"); !bytes.Equal(e.Value, []byte("3")) {
		t.Errorf("a = %q", e.Value)
	}
	if _, err := l.Commit(ctx, put("big", Revision{}, string(make([]byte, MaxEntry)))); !errors.Is(err, ErrFull) {
		t.Errorf("entry over its bound: %v", err)
	}
	chunk := string(make([]byte, MaxEntry-16))
	var full error
	for i := 0; i < MaxTotal/len(chunk)+1 && full == nil; i++ {
		_, full = l.Commit(ctx, put(string(rune('b'+i)), Revision{}, chunk))
	}
	if !errors.Is(full, ErrFull) {
		t.Errorf("document over its bound: %v", full)
	}
}

// A grant checked against one generation and applied after a reinstall
// must not land on the new generation, nor survive as the old one's.
func TestGrantAppliesOnlyToTheActiveGeneration(t *testing.T) {
	ctx := context.Background()
	l := NewLocal()
	install := func(gen string) {
		e, _ := l.Get(ctx, "instance/x")
		if _, err := l.Commit(ctx, Command{Kind: KindInstance, Key: "instance/x", IfRevision: e.Revision, Value: []byte(`{"id":"x","generation":"` + gen + `"}`), Instance: "x", Generation: gen}); err != nil {
			t.Fatal(err)
		}
	}
	grant := func(gen string) error {
		e, _ := l.Get(ctx, "instance/x")
		_, err := l.Commit(ctx, Command{Kind: KindGrant, Key: GrantPrefix("x", gen) + "p", Value: []byte("g"), Instance: "x", Generation: gen, IfRevision: e.Revision})
		return err
	}
	install("g1")
	if err := grant("g1"); err != nil {
		t.Fatal(err)
	}
	install("g2")
	if err := grant("g1"); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("paused grant of the old generation applied: %v", err)
	}
	if old, _ := l.List(ctx, GrantPrefix("x", "g1")); len(old) != 0 {
		t.Errorf("the ended generation kept its grants: %v", old)
	}
	e, _ := l.Get(ctx, "instance/x")
	if _, err := l.Commit(ctx, Command{Kind: KindGrant, Key: GrantPrefix("x", "g1") + "p", Instance: "x", Generation: "g2", IfRevision: e.Revision}); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("a grant keyed under another generation: %v", err)
	}
	// Checked against the manifest before an update of the same
	// generation, a grant does not land after it.
	if _, err := l.Commit(ctx, Command{Kind: KindGrant, Key: GrantPrefix("x", "g2") + "p", Value: []byte("g"), Instance: "x", Generation: "g2", IfRevision: Revision{Epoch: e.Revision.Epoch, Index: e.Revision.Index - 1}}); !errors.Is(err, ErrStaleInstance) {
		t.Errorf("a grant checked against an older manifest: %v", err)
	}
}

// A put would write grants and instances past their preconditions.
func TestPutCannotWriteGrantsOrInstances(t *testing.T) {
	ctx := context.Background()
	l := NewLocal()
	for _, key := range []string{"instance/x", GrantPrefix("x", "g1") + "p"} {
		if _, err := l.Commit(ctx, put(key, Revision{}, "v")); !errors.Is(err, ErrReserved) {
			t.Errorf("put %s: %v", key, err)
		}
	}
	if _, err := l.Commit(ctx, Command{Kind: KindInstance, Key: "instance/y", Instance: "x", Generation: "g1", Value: []byte(`{"id":"x","generation":"g1"}`)}); !errors.Is(err, ErrReserved) {
		t.Errorf("an instance written under another's key: %v", err)
	}
	for _, v := range []string{`{"id":"x","generation":"g2"}`, `{"id":"x","generation":"g1","removed":true}`, `{"id":"y","generation":"g1"}`, `{"generation":"g1"}`, `"g1"`} {
		if _, err := l.Commit(ctx, Command{Kind: KindInstance, Key: "instance/x", Instance: "x", Generation: "g1", Value: []byte(v)}); err == nil {
			t.Errorf("instance entry %s made g1 active", v)
		}
	}
}
