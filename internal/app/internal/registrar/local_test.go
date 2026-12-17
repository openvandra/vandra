package registrar

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestLocalRefusesStaleWritesAndKeepsItsBounds(t *testing.T) {
	ctx := context.Background()
	l := NewLocal()
	rev, err := l.Commit(ctx, "a", 0, []byte("1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Commit(ctx, "a", 0, []byte("2")); !errors.Is(err, ErrConflict) {
		t.Errorf("write that did not see the entry: %v", err)
	}
	if _, err := l.Commit(ctx, "a", rev, []byte("3")); err != nil {
		t.Fatal(err)
	}
	if e, _ := l.Get(ctx, "a"); !bytes.Equal(e.Value, []byte("3")) {
		t.Errorf("a = %q", e.Value)
	}
	if _, err := l.Commit(ctx, "big", 0, make([]byte, MaxEntry)); !errors.Is(err, ErrFull) {
		t.Errorf("entry over its bound: %v", err)
	}
	chunk := make([]byte, MaxEntry-16)
	var full error
	for i := 0; i < MaxTotal/len(chunk)+1 && full == nil; i++ {
		_, full = l.Commit(ctx, string(rune('b'+i)), 0, chunk)
	}
	if !errors.Is(full, ErrFull) {
		t.Errorf("document over its bound: %v", full)
	}
}
