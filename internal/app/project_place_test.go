package app

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// SQLite readers can see the old committed snapshot while a write is open.
type projectSnapshotStore struct {
	*state.MemStore
	writing          atomic.Bool
	snapshot         state.Page
	sessionsSnapshot *state.Page
	read             chan struct{}
}

func (s *projectSnapshotStore) Update(ctx context.Context, fn func(state.StoreTx) error) error {
	s.writing.Store(true)
	defer s.writing.Store(false)
	return s.MemStore.Update(ctx, fn)
}

func (s *projectSnapshotStore) ReadRows(ctx context.Context, collection string, after uint64, limit, maxBytes int) (state.Page, error) {
	if collection == sessions && s.sessionsSnapshot != nil && s.writing.Load() {
		return *s.sessionsSnapshot, nil
	}
	if collection == projects && s.writing.Load() {
		select {
		case s.read <- struct{}{}:
		default:
		}
		page := s.snapshot
		page.Rows = nil
		for _, row := range s.snapshot.Rows {
			if row.Version > after {
				page.Rows = append(page.Rows, row)
			}
		}
		return page, nil
	}
	return s.MemStore.ReadRows(ctx, collection, after, limit, maxBytes)
}

func TestProjectWorkerRefreshesAfterAConcurrentSnapshotRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	a := New()
	store := &projectSnapshotStore{MemStore: memStore(), read: make(chan struct{}, 1)}
	srv := openState(a, store)
	var err error
	store.snapshot, err = store.MemStore.ReadRows(ctx, projects, 0, sessionPage, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	root := realDir(t.TempDir())
	main, wt := filepath.Join(root, "repo"), filepath.Join(root, "worktree")
	if err := os.MkdirAll(filepath.Join(main, ".git", "worktrees", "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(main, ".git", "worktrees", "other")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	err = srv.Update(ctx, func(tx state.Tx) error {
		if err := a.addProject(tx, &apppb.AddProject{Path: wt}); err != nil {
			return err
		}
		// Start the worker while only the previous snapshot is readable.
		go func() { defer close(done); a.projectsLoop(ctx) }()
		select {
		case <-store.read:
		case <-ctx.Done():
			return ctx.Err()
		}
		if a.ownProject(wt) {
			t.Error("ownership published before commit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); <-done }()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !a.ownProject(wt) {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("committed worktree was missed after the old snapshot was read")
		}
	}
}

func TestSessionPlacementUsesRowsWhenProjectRefreshRunsBeforeSessionCommit(t *testing.T) {
	f := newFixture(t)
	f.stop()
	a := New(f.offered)
	store := &projectSnapshotStore{MemStore: memStore(), read: make(chan struct{}, 1)}
	srv := openState(a, store)
	reported(a)
	root := realDir(t.TempDir())
	main, wt := filepath.Join(root, "repo"), filepath.Join(root, "worktree")
	if err := os.MkdirAll(filepath.Join(main, ".git", "worktrees", "other"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+filepath.Join(main, ".git", "worktrees", "other")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := srv.Update(f.ctx, func(tx state.Tx) error {
		return a.addProject(tx, &apppb.AddProject{Path: wt})
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.ownProject(wt) {
		t.Fatal("test needs an ownership cache that has not refreshed")
	}
	store.snapshot, err = store.MemStore.ReadRows(f.ctx, projects, 0, sessionPage, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	priorSessions, err := store.MemStore.ReadRows(f.ctx, sessions, 0, sessionPage, 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	store.sessionsSnapshot = &priorSessions
	err = srv.Update(f.ctx, func(tx state.Tx) error {
		if err := a.create(tx, &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: wt}); err != nil {
			return err
		}
		// The refresh completes before this new session is visible to readers.
		refreshed := make(chan error, 1)
		go func() { refreshed <- a.placeProjects(f.ctx) }()
		select {
		case err := <-refreshed:
			return err
		case <-f.ctx.Done():
			return f.ctx.Err()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	err = srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		if s.GetCheckout() != "" {
			t.Errorf("session committed under main checkout after project refresh: %q", s.GetCheckout())
		}
		return a.removeProject(tx, &apppb.RemoveProject{Path: wt})
	})
	if err != nil {
		t.Fatal(err)
	}
	// The inverse stale cache must not retain ownership after removal either.
	if !a.ownProject(wt) {
		t.Fatal("test needs the old ownership cache after removal")
	}
	err = srv.Update(f.ctx, func(tx state.Tx) error {
		if err := a.create(tx, &apppb.CreateSession{Id: otherSid, Agent: "gate", Cwd: wt}); err != nil {
			return err
		}
		s, err := loadSession(tx, otherSid)
		if err == nil && s.GetCheckout() != main {
			t.Errorf("removed project's stale cache placed session: %q", s.GetCheckout())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
