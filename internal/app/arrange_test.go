package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestSessionsKeepWhereTheUserPlacedThem(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: otherSid, Cwd: t.TempDir()})
	f.must("sessions.arrange", &apppb.ArrangeSessions{Sessions: []*apppb.SessionPlace{
		{SessionId: sid, Pinned: proto.Bool(true), Rank: proto.Int64(1)},
		{SessionId: otherSid, Rank: proto.Int64(2)},
		// Gone meanwhile, it is left out.
		{SessionId: "goneaaaaaaaaaaaaaaaaaaaaaa", Rank: proto.Int64(3)},
	}})
	if s := f.session(sid); !s.GetPinned() || s.GetRank() != 1 {
		t.Fatalf("session %v", s)
	}
	if s := f.session(otherSid); s.GetPinned() || s.GetRank() != 2 {
		t.Fatalf("other %v", s)
	}
	f.must("sessions.arrange", &apppb.ArrangeSessions{Sessions: []*apppb.SessionPlace{{SessionId: sid, Pinned: proto.Bool(false)}}})
	if s := f.session(sid); s.GetPinned() || s.GetRank() != 0 {
		t.Fatalf("unpinned %v", s)
	}

	for _, bad := range []*apppb.ArrangeSessions{
		{Sessions: []*apppb.SessionPlace{{SessionId: "invalid", Rank: proto.Int64(1)}}},
		{Sessions: []*apppb.SessionPlace{{SessionId: sid, Rank: proto.Int64(-1)}}},
		{Sessions: []*apppb.SessionPlace{{SessionId: sid, Rank: proto.Int64(maxRank + 1)}}},
		{Sessions: make([]*apppb.SessionPlace, maxArranged+1)},
	} {
		f.reject("invalid", "sessions.arrange", bad)
	}
}

func TestProjectsKeepWhereTheUserPlacedThem(t *testing.T) {
	f := newFixture(t)
	added, listed := t.TempDir(), t.TempDir()
	f.must("project.add", &apppb.AddProject{Path: added})
	gone := filepath.Join(t.TempDir(), "gone")
	f.must("projects.arrange", &apppb.ArrangeProjects{Projects: []*apppb.ProjectPlace{
		{Path: added, Rank: 2},
		// Listed for its sessions alone, it is added to keep its place.
		{Path: listed, Rank: 1},
		// No directory now, it has no place to keep.
		{Path: gone, Rank: 3},
	}})
	// Rows are kept by real path, as agents record where they ran.
	if p := f.project(projectKey(added, false)); p.GetRank() != 2 {
		t.Fatalf("added %v", p)
	}
	if p := f.project(projectKey(listed, false)); p.GetRank() != 1 || p.GetHidden() {
		t.Fatalf("listed %v", p)
	}
	if _, ok := f.rows(projects)[gone]; ok {
		t.Fatal("a directory gone was added")
	}
	// One removed keeps its place, still removed.
	f.must("project.remove", &apppb.RemoveProject{Path: listed})
	f.must("projects.arrange", &apppb.ArrangeProjects{Projects: []*apppb.ProjectPlace{{Path: listed, Rank: 5}}})
	if p := f.project(listed); p.GetRank() != 5 || !p.GetHidden() {
		t.Fatalf("removed %v", p)
	}
	// Added again, it keeps its place.
	f.must("project.add", &apppb.AddProject{Path: added})
	if p := f.project(projectKey(added, false)); p.GetRank() != 2 {
		t.Fatalf("added again %v", p)
	}

	for _, bad := range []*apppb.ArrangeProjects{
		{Projects: []*apppb.ProjectPlace{{Path: "relative", Rank: 1}}},
		{Projects: []*apppb.ProjectPlace{{Path: added, Rank: -1}}},
		{Projects: make([]*apppb.ProjectPlace, maxArranged+1)},
	} {
		f.reject("invalid", "projects.arrange", bad)
	}
}

func TestOnlyDevicesArrangeTheSidebar(t *testing.T) {
	f := newFixture(t)
	create(f)
	for _, peer := range []keywire.Peer{{Role: keywire.RoleGuest}, {Role: keywire.RoleOwner, Node: keywire.NodeID{9}}} {
		for name, payload := range map[string]proto.Message{
			"sessions.arrange": &apppb.ArrangeSessions{Sessions: []*apppb.SessionPlace{{SessionId: sid, Pinned: proto.Bool(true), Rank: proto.Int64(1)}}},
			"projects.arrange": &apppb.ArrangeProjects{Projects: []*apppb.ProjectPlace{{Path: "/synthetic/project", Rank: 1}}},
		} {
			b, err := proto.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			err = f.srv.Update(f.ctx, func(tx state.Tx) error {
				return f.app.commands()[name](f.ctx, state.Call{Tx: tx, Peer: peer, Payload: b})
			})
			var rejection *state.Rejection
			if !errors.As(err, &rejection) || rejection.Code != "forbidden" {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
	if s := f.session(sid); s.GetPinned() || s.GetRank() != 0 {
		t.Fatal("rejected arrangement changed session")
	}
}

func TestStaleReorderDoesNotChangePins(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: otherSid, Cwd: t.TempDir()})
	stale := &apppb.ArrangeSessions{Sessions: []*apppb.SessionPlace{
		{SessionId: otherSid, Rank: proto.Int64(1)}, {SessionId: sid, Rank: proto.Int64(2)},
	}}
	f.must("sessions.arrange", &apppb.ArrangeSessions{Sessions: []*apppb.SessionPlace{{SessionId: sid, Pinned: proto.Bool(true)}}})
	f.must("sessions.arrange", stale)
	if s := f.session(sid); !s.GetPinned() || s.GetRank() != 2 {
		t.Fatalf("stale reorder reversed pin: %v", s)
	}
	f.must("sessions.arrange", &apppb.ArrangeSessions{Sessions: []*apppb.SessionPlace{{SessionId: sid, Pinned: proto.Bool(false)}}})
	if s := f.session(sid); s.GetPinned() || s.GetRank() != 0 {
		t.Fatalf("unpin: %v", s)
	}
	if s := f.session(otherSid); s.GetPinned() || s.GetRank() != 1 {
		t.Fatalf("pin changed another session: %v", s)
	}
}

func TestRejectedProjectBatchDoesNotClaimAWorktree(t *testing.T) {
	f := newFixture(t)
	root := realDir(t.TempDir())
	for i := 0; i < maxProjects-1; i++ {
		dir := filepath.Join(root, strconv.Itoa(i))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		f.must("project.add", &apppb.AddProject{Path: dir})
	}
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
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: wt})
	before := f.app.ownProjects.Load()
	m := &apppb.ArrangeProjects{Projects: []*apppb.ProjectPlace{{Path: wt, Rank: 1}, {Path: main, Rank: 2}}}
	f.reject("limit", "projects.arrange", m)
	if len(f.rows(projects)) != maxProjects-1 || string(f.rows(projectCount)[projectCountID]) != strconv.Itoa(maxProjects-1) {
		t.Fatal("rejected batch changed persisted projects")
	}
	if f.app.ownProject(wt) || len(*f.app.ownProjects.Load()) != len(*before) {
		t.Fatal("rejected batch changed worktree ownership")
	}
	// Even a valid batch must not publish ownership inside its transaction.
	m.Projects = m.Projects[:1]
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := f.app.arrangeProjects(tx, keywire.Peer{Role: keywire.RoleMember}, m); err != nil {
			return err
		}
		if f.app.ownProject(wt) {
			t.Error("ownership published before commit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The worker refreshes ownership and places the existing session after commit.
	f.waitSession(sid, func(s *apppb.Session) bool { return s.GetCheckout() == "" })
	if len(f.rows(projects)) != maxProjects {
		t.Fatal("committed worktree was not claimed")
	}
}

// SQLite readers can see the old committed snapshot while a write is open.
type projectSnapshotStore struct {
	state.Store
	writing          atomic.Bool
	snapshot         state.Page
	sessionsSnapshot *state.Page
	read             chan struct{}
}

func (s *projectSnapshotStore) Update(ctx context.Context, fn func(state.StoreTx) error) error {
	s.writing.Store(true)
	defer s.writing.Store(false)
	return s.Store.Update(ctx, fn)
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
	return s.Store.ReadRows(ctx, collection, after, limit, maxBytes)
}

func TestProjectWorkerRefreshesAfterAConcurrentSnapshotRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	a := New()
	store := &projectSnapshotStore{Store: memStore(), read: make(chan struct{}, 1)}
	srv := openState(a, store)
	var err error
	store.snapshot, err = store.Store.ReadRows(ctx, projects, 0, sessionPage, 4<<20)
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
		if err := a.arrangeProjects(tx, keywire.Peer{Role: keywire.RoleMember}, &apppb.ArrangeProjects{Projects: []*apppb.ProjectPlace{{Path: wt, Rank: 1}}}); err != nil {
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
	for _, command := range []string{"project.add", "projects.arrange"} {
		t.Run(command, func(t *testing.T) {
			f := newFixture(t)
			f.stop()
			a := New(f.offered)
			store := &projectSnapshotStore{Store: memStore(), read: make(chan struct{}, 1)}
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
				if command == "project.add" {
					return a.addProject(tx, &apppb.AddProject{Path: wt})
				}
				return a.arrangeProjects(tx, keywire.Peer{Role: keywire.RoleMember}, &apppb.ArrangeProjects{Projects: []*apppb.ProjectPlace{{Path: wt, Rank: 1}}})
			})
			if err != nil {
				t.Fatal(err)
			}
			if a.ownProject(wt) {
				t.Fatal("test needs an ownership cache that has not refreshed")
			}
			store.snapshot, err = store.Store.ReadRows(f.ctx, projects, 0, sessionPage, 4<<20)
			if err != nil {
				t.Fatal(err)
			}
			priorSessions, err := store.Store.ReadRows(f.ctx, sessions, 0, sessionPage, 4<<20)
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
		})
	}
}
