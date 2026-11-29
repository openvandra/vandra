package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckoutOfFindsTheMainCheckout(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(main, ".git", "worktrees", "wt", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Wherever the agent keeps it: inside the repository or elsewhere.
	inside := filepath.Join(main, ".agent", "worktrees", "wt")
	write(t, filepath.Join(inside, ".git"), "gitdir: "+filepath.Join(main, ".git", "worktrees", "wt")+"\n")
	elsewhere := filepath.Join(root, "agent-home", "worktrees", "abc", "repo")
	write(t, filepath.Join(elsewhere, ".git"), "gitdir: ../../../../repo/.git/worktrees/wt")
	for _, dir := range []string{inside, elsewhere} {
		if got := checkoutOf(dir); got != main {
			t.Errorf("checkoutOf(%s) = %q, want %q", dir, got, main)
		}
	}
}

func TestCheckoutOfIgnoresWhatIsNoLinkedWorktree(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "plain", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "repo", ".git", "modules", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "sub", ".git"), "gitdir: "+filepath.Join(root, "repo", ".git", "modules", "sub"))
	write(t, filepath.Join(root, "ofbare", ".git"), "gitdir: "+filepath.Join(root, "bare.git", "worktrees", "x"))
	write(t, filepath.Join(root, "gone", ".git"), "gitdir: "+filepath.Join(root, "nothing", ".git", "worktrees", "x"))
	write(t, filepath.Join(root, "junk", ".git"), "not a git file")
	write(t, filepath.Join(root, "long", ".git"), strings.Repeat("x", maxGitFile+10))
	for _, name := range []string{"plain", "sub", "ofbare", "gone", "junk", "long", "missing"} {
		if got := checkoutOf(filepath.Join(root, name)); got != "" {
			t.Errorf("%s: checkoutOf = %q, want none", name, got)
		}
	}
}

func TestPlaceFindsRemovedAgentWorktrees(t *testing.T) {
	root := t.TempDir()
	a := &App{}
	for _, agent := range []string{".claude", ".codex"} {
		dir := filepath.Join(root, agent, "worktrees", "x")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{dir, filepath.Join(dir, "sub"), filepath.Join(dir, ".codex", "worktrees", "nested")} {
			if got, _ := a.place(path); got != root {
				t.Errorf("place(%s) = %q, want %q", path, got, root)
			}
		}
		for _, path := range []string{filepath.Dir(dir), filepath.Join(root, agent, "other", "x")} {
			if got, _ := a.place(path); got != "" {
				t.Errorf("place(%s) = %q, want none", path, got)
			}
		}
	}
}

func TestPlacePrefersTheLiveLinkedWorktree(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "repo")
	gitdir := filepath.Join(main, ".git", "worktrees", "x")
	if err := os.MkdirAll(gitdir, 0o700); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	for _, agent := range []string{".claude", ".codex"} {
		dir := filepath.Join(root, agent, "worktrees", "x")
		write(t, filepath.Join(dir, ".git"), "gitdir: "+gitdir+"\n")
		if got, _ := a.place(dir); got != main {
			t.Errorf("place(%s) = %q, want %q", dir, got, main)
		}
	}
}

func TestPlaceMarksTheHomeDirectory(t *testing.T) {
	home := t.TempDir()
	a := &App{Home: home}
	if _, h := a.place(home + "/"); !h {
		t.Error("home not marked")
	}
	if _, h := a.place(filepath.Join(home, "code")); h {
		t.Error("a directory in home marked as home")
	}
	if _, h := (&App{}).place(home); h {
		t.Error("marked with no home known")
	}
}

func TestBranchOfReadsTheWorktreesHead(t *testing.T) {
	root := t.TempDir()
	gd := filepath.Join(root, "repo", ".git", "worktrees", "wt")
	wt := filepath.Join(root, "wt")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+gd+"\n")
	write(t, filepath.Join(gd, "HEAD"), "ref: refs/heads/feat/login\n")
	if got := branchOf(wt); got != "feat/login" {
		t.Errorf("on a branch: %q", got)
	}
	write(t, filepath.Join(gd, "HEAD"), "0123456789abcdef0123456789abcdef01234567\n")
	if got := branchOf(wt); got != "" {
		t.Errorf("detached: %q", got)
	}
	if got := branchOf(filepath.Join(root, "repo")); got != "" {
		t.Errorf("no linked worktree: %q", got)
	}
}
