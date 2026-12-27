package app

import (
	"os"
	"path/filepath"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func queryBranch(t *testing.T, path string) (string, error) {
	t.Helper()
	args, err := proto.Marshal(&apppb.ReadBranch{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	b, err := (branchReader{&App{Home: t.TempDir()}}).Query(t.Context(), keywire.Peer{}, args)
	if err != nil {
		return "", err
	}
	out := &apppb.Branch{}
	if err := proto.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	return out.GetName(), nil
}

// Reading HEAD must agree with git for every kind of checkout, and give no
// branch where the directory is not a checkout's own.
func TestBranchAgreesWithGit(t *testing.T) {
	main := worktreeRepo(t)
	root := realTempDir(t)
	linked := filepath.Join(root, "linked")
	detached := filepath.Join(root, "detached")
	runWorktreeGit(t, main, "worktree", "add", "-b", "feature/x", linked)
	runWorktreeGit(t, main, "worktree", "add", "--detach", detached)
	sub := filepath.Join(main, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	reftable := realTempDir(t)
	runWorktreeGit(t, reftable, "init", "--ref-format=reftable", "-b", "trunk")
	want := map[string]string{
		main:           "main",
		linked:         "feature/x",
		detached:       "",
		sub:            "",
		realTempDir(t): "",
		reftable:       "trunk",
	}
	for path, branch := range want {
		got, err := queryBranch(t, path)
		if err != nil || got != branch {
			t.Errorf("branch of %s = %q, %v; want %q", path, got, err, branch)
		}
	}
}

func TestBranchRejectsBadPaths(t *testing.T) {
	for _, path := range []string{"relative", "/a/../b", filepath.Join(realTempDir(t), "missing")} {
		if _, err := queryBranch(t, path); err == nil {
			t.Errorf("branch of %q succeeded", path)
		}
	}
}
