package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

// A session row that cannot be read must not stop the Node placing the others.
func TestPlacementSkipsAnUnreadableSessionRow(t *testing.T) {
	f := newFixture(t)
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
	id := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: id, Cwd: wt, Agent: "gate"})
	if f.session(id).GetCheckout() == "" {
		t.Fatal("the worktree session was not placed with its repository")
	}
	bad, garbage := uri.NewID().String(), []byte{0xff}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := tx.Put(sessions, bad, garbage); err != nil {
			return err
		}
		return f.app.addProject(tx, &apppb.AddProject{Path: wt})
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.app.placeProjects(f.ctx); err != nil {
		t.Fatalf("placement stopped at the unreadable row: %v", err)
	}
	if got := f.session(id).GetCheckout(); got != "" {
		t.Fatalf("the project's own session kept checkout %q", got)
	}
	if got := f.rows(sessions)[bad]; string(got) != string(garbage) {
		t.Fatalf("the unreadable row was changed: %q", got)
	}
}
