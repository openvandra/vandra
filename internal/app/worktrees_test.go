package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func worktreeRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := realTempDir(t)
	runWorktreeGit(t, dir, "init", "-b", "main")
	runWorktreeGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "initial")
	return dir
}

func runWorktreeGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func queryWorktrees(ctx context.Context, path string) (*apppb.Worktrees, error) {
	args, err := proto.Marshal(&apppb.ListWorktrees{Path: path})
	if err != nil {
		return nil, err
	}
	b, err := (worktreeLister{&App{Home: os.TempDir()}}).Query(ctx, keywire.Peer{}, args)
	if err != nil {
		return nil, err
	}
	out := &apppb.Worktrees{}
	return out, proto.Unmarshal(b, out)
}

func TestWorktreesListsCheckouts(t *testing.T) {
	main := worktreeRepo(t)
	root := realTempDir(t)
	linked := filepath.Join(root, "linked")
	detached := filepath.Join(root, "detached")
	gone := filepath.Join(root, "gone")
	locked := filepath.Join(root, "locked")
	runWorktreeGit(t, main, "worktree", "add", "-b", "feature", linked)
	runWorktreeGit(t, main, "worktree", "add", "--detach", detached)
	runWorktreeGit(t, main, "worktree", "add", "-b", "removed", gone)
	runWorktreeGit(t, main, "worktree", "add", "--detach", locked)
	runWorktreeGit(t, main, "worktree", "lock", locked)
	for _, path := range []string{gone, locked} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]*apppb.Checkout{
		main:     {Path: main, Branch: "main"},
		linked:   {Path: linked, Branch: "feature"},
		detached: {Path: detached},
		gone:     {Path: gone, Branch: "removed", Gone: true},
		locked:   {Path: locked, Gone: true},
	}
	for _, path := range []string{main, linked, detached} {
		out, err := queryWorktrees(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if out.GetPartial() || len(out.GetCheckouts()) != len(want) || out.GetCheckouts()[0].GetPath() != main {
			t.Fatalf("listing = %v", out)
		}
		for _, c := range out.GetCheckouts() {
			if !proto.Equal(c, want[c.GetPath()]) {
				t.Errorf("checkout = %v, want %v", c, want[c.GetPath()])
			}
		}
	}
}

func TestWorktreesOutsideRepository(t *testing.T) {
	worktreeRepo(t)
	out, err := queryWorktrees(t.Context(), realTempDir(t))
	if err != nil || len(out.GetCheckouts()) != 0 || out.GetPartial() {
		t.Fatalf("listing = %v, error %v", out, err)
	}
}

func TestWorktreesRejectsBadPaths(t *testing.T) {
	root := realTempDir(t)
	writeFiles(t, root, "file.txt")
	for path, code := range map[string]string{
		"":                                "invalid",
		"relative":                        "invalid",
		root + string(filepath.Separator): "invalid",
		filepath.Join(root, "x") + string(filepath.Separator) + "..": "invalid",
		filepath.Join(root, "missing"):                               "not_found",
		filepath.Join(root, "file.txt"):                              "not_found",
	} {
		var r *state.Rejection
		if _, err := queryWorktrees(t.Context(), path); !errors.As(err, &r) || r.Code != code {
			t.Errorf("worktrees %q: got %v, want %s", path, err, code)
		}
	}
	if _, err := (worktreeLister{&App{Home: os.TempDir()}}).Query(t.Context(), keywire.Peer{}, []byte{0xff}); err == nil {
		t.Fatal("malformed query accepted")
	}
}

func TestWorktreesStopAtTheLimit(t *testing.T) {
	porcelain := func(n int) []byte {
		var b []byte
		for i := range n {
			b = fmt.Appendf(b, "worktree /w/%d\x00detached\x00\x00", i)
		}
		return b
	}
	if out := parseWorktrees(porcelain(maxCheckouts)); len(out.GetCheckouts()) != maxCheckouts || out.GetPartial() {
		t.Fatalf("exact limit: %d checkouts, partial %v", len(out.GetCheckouts()), out.GetPartial())
	}
	if out := parseWorktrees(porcelain(maxCheckouts + 1)); len(out.GetCheckouts()) != maxCheckouts || !out.GetPartial() {
		t.Fatalf("past the limit: %d checkouts, partial %v", len(out.GetCheckouts()), out.GetPartial())
	}
}

func TestWorktreesListFreeBranchesAndMain(t *testing.T) {
	repo := worktreeRepo(t)
	commit := func(branch string, at int) {
		date := fmt.Sprintf("GIT_COMMITTER_DATE=%d +0000", 1700000000+at)
		cmd := exec.CommandContext(t.Context(), "git", "-C", repo, "-c", "user.name=Test",
			"-c", "user.email=test@example.invalid", "commit-tree", "-p", "main", "-m", branch, "main^{tree}")
		cmd.Env = append(os.Environ(), date)
		b, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		runWorktreeGit(t, repo, "update-ref", "refs/heads/"+branch, strings.TrimSpace(string(b)))
	}
	commit("old", 1)
	commit("new", 2)
	commit("held", 3)
	runWorktreeGit(t, repo, "worktree", "add", filepath.Join(realTempDir(t), "held"), "held")
	runWorktreeGit(t, repo, "switch", "--detach")
	out, err := queryWorktrees(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	// main is checked out nowhere now, and the newest of all.
	if got := strings.Join(out.GetBranches(), " "); got != "main new old" || out.GetMain() != "main" {
		t.Fatalf("branches = %q, main = %q", got, out.GetMain())
	}
	runWorktreeGit(t, repo, "branch", "-m", "main", "trunk")
	runWorktreeGit(t, repo, "update-ref", "refs/remotes/origin/trunk", "trunk")
	runWorktreeGit(t, repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
	if out, err = queryWorktrees(t.Context(), repo); err != nil || out.GetMain() != "trunk" {
		t.Fatalf("main = %q, error %v", out.GetMain(), err)
	}
}

func TestWorktreesCancellation(t *testing.T) {
	main := worktreeRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	if _, err := queryWorktrees(ctx, main); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancellation", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancelled listing did not return promptly")
	}
}

// realTempDir resolves the temporary directory's symlinks (macOS's /var is
// one), as git reports checkouts by their real paths.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWorktreesPreservesSymlinkSpelling(t *testing.T) {
	main := worktreeRepo(t)
	linked := filepath.Join(realTempDir(t), "linked")
	runWorktreeGit(t, main, "worktree", "add", "-b", "topic", linked)
	for _, checkout := range []string{main, linked} {
		mkdirs(t, checkout, "sub/deep")
		alias := filepath.Join(realTempDir(t), "project")
		if err := os.Symlink(checkout, alias); err != nil {
			t.Fatal(err)
		}
		for _, suffix := range []string{"", "sub/deep"} {
			out, err := queryWorktrees(t.Context(), filepath.Join(alias, suffix))
			if err != nil {
				t.Fatal(err)
			}
			for i, real := range []string{main, linked} {
				want := real
				if real == checkout {
					want = alias
				}
				if out.GetCheckouts()[i].GetPath() != want {
					t.Fatalf("listing = %v, want checkout %q", out, want)
				}
			}
		}
	}
}
