package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestAddWorktree(t *testing.T) {
	main := worktreeRepo(t)
	source := filepath.Join(realTempDir(t), "source")
	runWorktreeGit(t, main, "worktree", "add", "-b", "source", source)
	runWorktreeGit(t, source, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "source")
	sub := filepath.Join(source, "sub")
	mkdirs(t, source, "sub")
	for _, cwd := range []string{main, sub} {
		t.Run(filepath.Base(cwd), func(t *testing.T) {
			f := newFixture(t)
			f.app.Worktrees = filepath.Join(realTempDir(t), "worktrees")
			branch := "session/" + filepath.Base(cwd)
			checkout, err := queryAddWorktree(t.Context(), f.app, cwd, branch)
			if err != nil {
				t.Fatal(err)
			}
			dir := checkout.GetPath()
			if filepath.Dir(dir) != f.app.Worktrees || !validID(filepath.Base(dir)) || !cleanAbs(dir) || checkout.GetBranch() != branch {
				t.Fatalf("checkout = %v", checkout)
			}
			f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: dir})
			if got := runWorktreeGit(t, dir, "branch", "--show-current"); got != branch {
				t.Fatalf("branch = %q, want %q", got, branch)
			}
			if got, want := runWorktreeGit(t, dir, "rev-parse", "HEAD"), runWorktreeGit(t, cwd, "rev-parse", "HEAD"); got != want {
				t.Fatalf("HEAD = %q, want source HEAD %q", got, want)
			}
			runWorktreeGit(t, main, "show-ref", "--verify", "refs/heads/"+branch)
		})
	}
}

func TestAddWorktreeNamesItsBranch(t *testing.T) {
	main := worktreeRepo(t)
	f := newFixture(t)
	f.app.Worktrees = filepath.Join(realTempDir(t), "worktrees")
	first, err := queryAddWorktree(t.Context(), f.app, main, "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := queryAddWorktree(t.Context(), f.app, main, "")
	if err != nil {
		t.Fatal(err)
	}
	// Both in one minute, unless the test straddles one.
	named := regexp.MustCompile(`^vandra/\d{4}-\d{4}(-2)?$`)
	for _, c := range []*apppb.Checkout{first, second} {
		if got := runWorktreeGit(t, c.GetPath(), "branch", "--show-current"); got != c.GetBranch() || !named.MatchString(got) {
			t.Fatalf("branch = %q, checkout = %v", got, c)
		}
	}
	if first.GetBranch() == second.GetBranch() {
		t.Fatalf("both worktrees are on %q", first.GetBranch())
	}
}

func TestAddWorktreeFromABranch(t *testing.T) {
	repo := worktreeRepo(t)
	runWorktreeGit(t, repo, "branch", "base")
	runWorktreeGit(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "ahead of base")
	f := newFixture(t)
	f.app.Worktrees = filepath.Join(realTempDir(t), "worktrees")
	from, err := queryAdd(t.Context(), f.app, &apppb.AddWorktree{Path: repo, Branch: "topic", From: "base"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := runWorktreeGit(t, from.GetPath(), "rev-parse", "HEAD"), runWorktreeGit(t, repo, "rev-parse", "base"); got != want {
		t.Fatalf("started at %s, want base %s", got, want)
	}
	for name, q := range map[string]*apppb.AddWorktree{
		"from no branch": {Path: repo, Branch: "x", From: "missing"},
		"from a commit":  {Path: repo, Branch: "x", From: "HEAD~1"},
		"from an option": {Path: repo, Branch: "x", From: "--orphan"},
	} {
		var r *state.Rejection
		if _, err := queryAdd(t.Context(), f.app, q); !errors.As(err, &r) || r.Code != "invalid" {
			t.Errorf("%s: error = %v, want invalid", name, err)
		}
	}
}

func TestAddWorktreeRejectsInvalidInput(t *testing.T) {
	main := worktreeRepo(t)
	for _, tc := range []struct {
		name, branch, cwd, code string
	}{
		{"invalid name", "bad name", main, "invalid"},
		{"option", "--detach", main, "invalid"},
		{"NUL", "bad\x00name", main, "invalid"},
		{"existing branch", "main", main, "invalid"},
		{"no repository", "feature", realTempDir(t), "invalid"},
		{"previous branch shorthand", "@{-1}", main, "invalid"},
		{"empty cwd", "feature", "", "invalid"},
		{"relative cwd", "feature", "relative", "invalid"},
		{"unclean cwd", "feature", main + "/", "invalid"},
		{"missing cwd", "feature", filepath.Join(main, "missing"), "not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScratchFixture(t, realTempDir(t))
			f.app.Worktrees = filepath.Join(realTempDir(t), "worktrees")
			var rejection *state.Rejection
			if _, err := queryAddWorktree(t.Context(), f.app, tc.cwd, tc.branch); !errors.As(err, &rejection) || rejection.Code != tc.code {
				t.Fatalf("add error = %v, want %s", err, tc.code)
			}
			if _, err := os.Stat(f.app.Worktrees); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected create made a worktree root: %v", err)
			}
			if len(f.rows(sessions)) != 0 {
				t.Fatal("rejected create saved a session")
			}
		})
	}
}

func TestAddWorktreeCancellation(t *testing.T) {
	main := worktreeRepo(t)
	f := newFixture(t)
	f.app.Worktrees = filepath.Join(realTempDir(t), "worktrees")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	_, err := queryAddWorktree(ctx, f.app, main, "feature")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("create error = %v, want cancellation", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancelled create did not return promptly")
	}
	if _, err := os.Stat(f.app.Worktrees); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled create made a worktree root: %v", err)
	}
}

type failSessionTx struct{ state.Tx }

var errSessionSave = errors.New("session save failed")

func (tx failSessionTx) Put(collection, id string, b []byte) error {
	if collection == sessions {
		return errSessionSave
	}
	return tx.Tx.Put(collection, id, b)
}

func TestAddedWorktreeSurvivesSaveFailure(t *testing.T) {
	main := worktreeRepo(t)
	f := newFixture(t)
	f.app.Worktrees = filepath.Join(realTempDir(t), "worktrees")
	checkout, err := queryAddWorktree(t.Context(), f.app, main, "feature")
	if err != nil {
		t.Fatal(err)
	}
	err = f.srv.Update(f.ctx, func(tx state.Tx) error {
		return f.app.create(failSessionTx{tx}, &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: checkout.GetPath()})
	})
	if !errors.Is(err, errSessionSave) {
		t.Fatalf("create error = %v, want save failure", err)
	}
	dir := checkout.GetPath()
	if got := runWorktreeGit(t, dir, "branch", "--show-current"); got != "feature" {
		t.Fatalf("worktree branch after save failure = %q", got)
	}
	if len(f.rows(sessions)) != 0 {
		t.Fatal("failed create saved a session")
	}
}

func queryAddWorktree(ctx context.Context, a *App, path, branch string) (*apppb.Checkout, error) {
	return queryAdd(ctx, a, &apppb.AddWorktree{Path: path, Branch: branch})
}

func queryAdd(ctx context.Context, a *App, q *apppb.AddWorktree) (*apppb.Checkout, error) {
	args, err := proto.Marshal(q)
	if err != nil {
		return nil, err
	}
	b, err := (worktreeAdder{a}).Query(ctx, keywire.Peer{}, args)
	if err != nil {
		return nil, err
	}
	out := &apppb.Checkout{}
	return out, proto.Unmarshal(b, out)
}

func TestAddWorktreeThroughSymlink(t *testing.T) {
	main := worktreeRepo(t)
	alias := filepath.Join(realTempDir(t), "project")
	if err := os.Symlink(main, alias); err != nil {
		t.Fatal(err)
	}
	mkdirs(t, main, "sub")
	f := newFixture(t)
	f.app.Worktrees = filepath.Join(realTempDir(t), "worktrees")
	checkout, err := queryAddWorktree(t.Context(), f.app, filepath.Join(alias, "sub"), "feature")
	if err != nil {
		t.Fatal(err)
	}
	out, err := queryWorktrees(t.Context(), alias)
	if err != nil {
		t.Fatal(err)
	}
	if out.GetCheckouts()[0].GetPath() != alias || !proto.Equal(out.GetCheckouts()[1], checkout) {
		t.Fatalf("listing = %v, added %v", out, checkout)
	}
}

// Rerunning worktree.add with the same command key (e.g. after the worktree
// was created but before the command outcome was recorded) must return the
// existing checkout for both explicit and auto-named branches without making
// a second worktree or failing "branch already exists".
func TestAddWorktreeIdempotentByCommandKey(t *testing.T) {
	for _, tc := range []struct {
		name   string
		branch string
		cmdID  [16]byte
	}{
		{"explicit branch", "feature-idempotent", [16]byte{1, 2, 3}},
		{"auto branch", "", [16]byte{4, 5, 6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := worktreeRepo(t)
			f := newFixture(t)
			f.app.Worktrees = filepath.Join(realTempDir(t), "worktrees")
			dirID := worktreeIDForCommand(keywire.Key{9}, tc.cmdID)
			payload, err := proto.Marshal(&apppb.AddWorktree{Path: main, Branch: tc.branch})
			if err != nil {
				t.Fatal(err)
			}
			firstRaw, err := f.app.addWorktreePayload(t.Context(), dirID, payload)
			if err != nil {
				t.Fatalf("first worktree.add: %v", err)
			}
			secondRaw, err := f.app.addWorktreePayload(t.Context(), dirID, payload)
			if err != nil {
				t.Fatalf("rerun worktree.add: %v", err)
			}
			var first, second apppb.Checkout
			if err := proto.Unmarshal(firstRaw, &first); err != nil {
				t.Fatal(err)
			}
			if err := proto.Unmarshal(secondRaw, &second); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(&first, &second) {
				t.Fatalf("rerun checkout mismatch: %v vs %v", &first, &second)
			}
			entries, err := os.ReadDir(f.app.Worktrees)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("worktree directories = %d, want 1", len(entries))
			}
		})
	}
}
