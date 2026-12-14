//go:build !windows

package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/safegit"
	"github.com/Bowl42/vandra/internal/apppb"
)

// A session can point the Node at any directory; one whose repository
// configures programs for git to run must not get them run by the Node
// when it lists changes or files or makes a worktree.
func TestNodeGitRunsNoRepositoryProgram(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo, marks := t.TempDir(), t.TempDir()
	filesGit(t, repo, "init", "-b", "main")
	writeText := func(path, text string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	writeText(filepath.Join(repo, "a.txt"), "one\n", 0o600)
	writeText(filepath.Join(repo, ".gitattributes"), "*.txt filter=a=b diff=x=y\n", 0o600)
	filesGit(t, repo, "add", ".")
	filesGit(t, repo, "commit", "-m", "test: base")
	writeText(filepath.Join(repo, "a.txt"), "two\n", 0o600)
	writeText(filepath.Join(repo, "new.txt"), "new\n", 0o600)
	touch := func(name string) string { return "touch " + filepath.Join(marks, name) }
	monitor := filepath.Join(t.TempDir(), "fsmonitor.sh")
	writeText(monitor, "#!/bin/sh\n"+touch("fsmonitor")+"\n", 0o700)
	writeText(filepath.Join(repo, ".git", "hooks", "post-checkout"), "#!/bin/sh\n"+touch("hook")+"\n", 0o700)
	f, err := os.OpenFile(filepath.Join(repo, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("[hook \"x\"]\n\tevent = post-checkout\n\tcommand = " + touch("config-hook") + "\n" +
		"[filter \"a=b\"]\n\tclean = " + touch("clean") + "\n\tsmudge = " + touch("smudge") + "\n" +
		"[diff \"x=y\"]\n\ttextconv = " + touch("textconv") + "\n\tcommand = " + touch("diff-command") + "\n" +
		"[core]\n\tfsmonitor = " + monitor + "\n")
	if err == nil {
		err = f.Close()
	}
	if err != nil {
		t.Fatal(err)
	}

	c, err := changes(context.Background(), repo, apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := changedPaths(c); got != "a.txt +1 -1, new.txt +1 -0" {
		t.Errorf("changes %s", got)
	}
	queryFiles(t, nil, &apppb.FindFiles{Cwd: repo})
	a := &App{Worktrees: t.TempDir()}
	if _, err := a.addWorktreeFor(context.Background(), "", &apppb.AddWorktree{Path: repo, Branch: "made"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(marks)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("the Node ran the repository's %q", e.Name())
	}

	filesGit(t, repo, "config", "includeIf.onbranch:made-later.path", filepath.Join(t.TempDir(), "later.inc"))
	if _, err := a.addWorktreeFor(context.Background(), "", &apppb.AddWorktree{Path: repo, Branch: "made-later"}); !errors.Is(err, safegit.ErrConditionalInclude) {
		t.Errorf("a worktree whose branch would include more configuration: %v", err)
	}
}
