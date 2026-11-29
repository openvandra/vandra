package app

import (
	"bytes"
	"cmp"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// maxGitFile bounds what is read of a worktree's .git file, one line.
const maxGitFile = 4 << 10

// checkoutOf returns the main checkout of the git repository whose linked
// worktree dir is, or "" if it is none. A linked worktree's .git is a file
// naming its git directory, <main>/.git/worktrees/<name>; any agent's
// worktrees are found so, wherever it keeps them.
func checkoutOf(dir string) string {
	gd := gitDirOf(dir)
	if gd == "" {
		return ""
	}
	worktrees := filepath.Dir(gd)
	dotGit := filepath.Dir(worktrees)
	if filepath.Base(worktrees) != "worktrees" || filepath.Base(dotGit) != ".git" {
		return ""
	}
	main := filepath.Dir(dotGit)
	if st, err := os.Stat(dotGit); err != nil || !st.IsDir() || main == filepath.Clean(dir) {
		return ""
	}
	return main
}

// gitDirOf is the git directory a linked worktree's .git file names, or ""
// if dir has no such file.
func gitDirOf(dir string) string {
	f, err := os.Open(filepath.Join(dir, ".git"))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(f, maxGitFile))
	if err != nil {
		return ""
	}
	line, _, _ := bytes.Cut(b, []byte("\n"))
	gitdir, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("gitdir: "))
	if !ok {
		return ""
	}
	gd := filepath.Clean(string(gitdir))
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	return gd
}

// branchOf is the branch the linked worktree dir is on, or "" if it is
// none or detached.
func branchOf(dir string) string {
	gd := gitDirOf(dir)
	if gd == "" {
		return ""
	}
	f, err := os.Open(filepath.Join(gd, "HEAD"))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxGitFile))
	if err != nil {
		return ""
	}
	ref, ok := bytes.CutPrefix(bytes.TrimSpace(b), []byte("ref: refs/heads/"))
	if !ok || !utf8.Valid(ref) {
		return ""
	}
	return string(ref)
}

// agentCheckoutOf finds the first agent worktree in dir's path, even
// after its directory has been removed.
func agentCheckoutOf(dir string) string {
	var checkout string
	for dir = filepath.Clean(dir); filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		parent := filepath.Dir(dir)
		agent := filepath.Dir(parent)
		if filepath.Base(parent) == "worktrees" && (filepath.Base(agent) == ".claude" || filepath.Base(agent) == ".codex") {
			checkout = filepath.Dir(agent)
		}
	}
	return checkout
}

// place marks where dir is: a worktree's main checkout, unless it is a
// project of its own, and whether it is the user's home directory.
func (a *App) place(dir string) (checkout string, home bool) {
	if checkout = worktreeCheckout(dir); checkout != "" && a.ownProject(dir) {
		checkout = ""
	}
	return checkout, a.Home != "" && filepath.Clean(dir) == a.Home
}

// projectOf is the directory of the project a session in cwd is in, as
// sessions and history place it: its main checkout, or else cwd.
func (a *App) projectOf(cwd string) string {
	checkout, _ := a.place(cwd)
	return cmp.Or(checkout, cwd)
}
