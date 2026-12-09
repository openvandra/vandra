package claude

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
)

func keptFixture(t *testing.T) *Agent {
	t.Helper()
	a := &Agent{Engine: filepath.Join(t.TempDir(), "engine"), Projects: filepath.Join(t.TempDir(), "projects")}
	if err := a.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func storeKept(t *testing.T, a *Agent, used time.Time) *keptRun {
	t.Helper()
	k := &keptRun{ID: newID(), Group: "synthetic-group", Settings: "synthetic-settings", State: bridgeconv.State{Digest: "synthetic-digest"}, Used: used, Ready: true}
	dir := a.keptStore().dir(k.ID)
	for _, d := range []string{filepath.Join(dir, "work"), filepath.Join(dir, "project"), a.Projects} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "project"), a.keptStore().link(k.ID)); err != nil {
		t.Fatal(err)
	}
	if err := a.keptStore().save(k); err != nil {
		t.Fatal(err)
	}
	a.kept[k.ID] = k
	return k
}

func TestKeptStoreExpiryAndBounds(t *testing.T) {
	a := keptFixture(t)
	now := time.Now()
	old := storeKept(t, a, now.Add(-keptTTL-time.Second))
	fresh := storeKept(t, a, now)
	a.sweepKept(now)
	if _, err := os.Lstat(a.keptStore().link(old.ID)); !os.IsNotExist(err) {
		t.Fatal("expired project link retained")
	}
	if _, err := os.Stat(a.keptStore().dir(old.ID)); !os.IsNotExist(err) {
		t.Fatal("expired native data retained")
	}
	// Sparse synthetic data exercises the byte cap without allocating it.
	path := filepath.Join(a.keptStore().dir(fresh.ID), "project", "synthetic.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxKeptBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	a.sweepKept(now)
	if len(a.kept) != 0 {
		t.Fatal("oversized native data retained")
	}
	for i := 0; i < maxKept+2; i++ {
		storeKept(t, a, now.Add(time.Duration(i)*time.Second))
	}
	a.sweepKept(now)
	if len(a.kept) != maxKept {
		t.Fatalf("kept %d", len(a.kept))
	}
	for _, k := range a.kept {
		if k.Used.Before(now.Add(2 * time.Second)) {
			t.Fatal("retention was not LRU")
		}
	}
}

func TestKeptStoreRestartRejectsIncompleteCheckpoint(t *testing.T) {
	a := keptFixture(t)
	now := time.Now()
	good := storeKept(t, a, now)
	expired := storeKept(t, a, now.Add(-keptTTL-time.Second))
	interrupted := storeKept(t, a, now)
	interrupted.Ready = false
	if err := a.keptStore().save(interrupted); err != nil {
		t.Fatal(err)
	}
	a.Close()
	next := &Agent{Engine: a.Engine, Projects: a.Projects}
	if err := next.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.Close)
	if len(next.kept) != 1 || next.kept[good.ID] == nil {
		t.Fatal("valid native checkpoint not recovered")
	}
	for _, k := range []*keptRun{expired, interrupted} {
		if _, err := os.Stat(next.keptStore().dir(k.ID)); !os.IsNotExist(err) {
			t.Fatal("unsafe native checkpoint survived startup")
		}
	}
}
