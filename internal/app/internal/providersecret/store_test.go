package providersecret

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/plugin"
)

func TestRetention(t *testing.T) {
	current := Holding{Entry: strings.Repeat("a", 26), HoldingID: randomID(), Generation: plugin.NewGeneration()}
	store, err := New(t.TempDir(), func(string) (Holding, bool) { return current, true })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Change(Metadata{}, "", []byte("sample")); err == nil {
		t.Fatal("implicit mode")
	}
	var first Holding
	for index, mode := range []Mode{Replace, Rotate, Replace} {
		previous := current.Metadata
		value := []byte{byte('a' + index)}
		current.Metadata, err = Change(previous, mode, value)
		if err != nil || (mode == Rotate) != (previous.Lineage == current.Lineage) || previous.KeyID == current.KeyID || current.Version != previous.Version+1 {
			t.Fatal("change", err)
		}
		if index == 0 {
			first = current
		}
		if err = store.Stage(current, value); err != nil {
			t.Fatal(err)
		}
		if index == 2 {
			if err = store.Stage(current, []byte("other")); err == nil {
				t.Fatal("bad digest")
			}
			if _, err = store.Read(first); err != nil {
				t.Fatal(err)
			}
		}
		evicted, err := store.Settle(current)
		if err != nil || index == 2 && !slices.Equal(evicted, []string{first.KeyID}) {
			t.Fatal(evicted, err)
		}
	}
	if _, err = store.Read(first); err == nil {
		t.Fatal("retained oldest")
	}
	if err = os.WriteFile(store.path(current), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	paused, err := store.Reconcile([]Holding{current})
	if err != nil || !slices.Equal(paused, []string{current.Entry}) {
		t.Fatal(paused, err)
	}
	if _, err = store.Read(current); err == nil {
		t.Fatal("corrupt credential served")
	}
}

func TestHoldingFence(t *testing.T) {
	value := []byte("synthetic")
	meta, _ := Change(Metadata{}, Replace, value)
	current := Holding{strings.Repeat("b", 26), randomID(), plugin.NewGeneration(), meta}
	live := true
	store, err := New(t.TempDir(), func(string) (Holding, bool) { return current, live })
	if err != nil {
		t.Fatal(err)
	}
	invalid := current
	invalid.Entry = "../escape"
	if store.Stage(invalid, value) == nil {
		t.Fatal("invalid path")
	}
	old := current
	if err = store.Stage(old, value); err != nil {
		t.Fatal(err)
	}
	current.Generation = plugin.NewGeneration()
	if _, err = store.Settle(old); err == nil || store.Stage(old, value) == nil {
		t.Fatal("stale generation")
	}
	if _, err = os.Stat(store.staging(old)); !os.IsNotExist(err) {
		t.Fatal("stage survived")
	}
	current.HoldingID = randomID()
	if err = store.Stage(current, value); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Settle(current); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Remove(old.Entry, old.HoldingID); !ok || err != nil {
		t.Fatal(err)
	}
	if _, err = store.Read(current); err != nil {
		t.Fatal(err)
	}
	live = false
	if ok, err := store.Remove(current.Entry, current.HoldingID); !ok || err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(store.dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestCorruptStage(t *testing.T) {
	value := []byte("synthetic")
	meta, _ := Change(Metadata{}, Replace, value)
	current := Holding{strings.Repeat("d", 26), randomID(), plugin.NewGeneration(), meta}
	store, err := New(t.TempDir(), func(string) (Holding, bool) { return current, true })
	if err != nil {
		t.Fatal(err)
	}
	for _, startup := range []bool{true, false} {
		if err := store.Stage(current, value); err != nil {
			t.Fatal(err)
		}
		path := store.staging(current)
		if err := os.WriteFile(path, []byte("corrupted"), 0600); err != nil {
			t.Fatal(err)
		}
		if startup {
			if _, err := store.Reconcile([]Holding{current}); err != nil {
				t.Fatal(err)
			}
		} else if _, err := store.Settle(current); err != ErrInvalid {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("corrupt stage survived", err)
		}
	}
}

func TestStageDoesNotRemovePreviousHolding(t *testing.T) {
	value := []byte("synthetic")
	meta, _ := Change(Metadata{}, Replace, value)
	current := Holding{strings.Repeat("c", 26), randomID(), plugin.NewGeneration(), meta}
	store, err := New(t.TempDir(), func(string) (Holding, bool) { return current, true })
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Stage(current, value); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Settle(current); err != nil {
		t.Fatal(err)
	}
	old := current
	current.HoldingID = randomID()
	if err = store.Stage(current, value); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(store.path(old)); err != nil {
		t.Fatal(err)
	}
	current.KeyID = randomID()
	paused, err := store.Reconcile([]Holding{current})
	if err != nil || !slices.Equal(paused, []string{current.Entry}) {
		t.Fatal(paused, err)
	}
	if files, err := os.ReadDir(store.dir); err != nil || len(files) != 0 {
		t.Fatal("staging survived restart", err)
	}
}
