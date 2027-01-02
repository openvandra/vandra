package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"github.com/openvandra/vandra/internal/apppb"
)

// authorizePath refuses path unless scope reaches this Node and path falls
// within the scope's boundary. A project scope reaches its directory and
// verified linked worktrees of repositories inside it; a session scope
// (when allowSession is true) reaches only its session's directory.
func (a *App) authorizePath(ctx context.Context, scope *apppb.TokenScope, path string, allowSession bool) error {
	if err := a.scopeHere(scope); err != nil {
		return err
	}
	if !cleanAbs(path) {
		return invalid("path must be an absolute, clean path")
	}
	real := resolvedPath(path)
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network:
		return nil
	case *apppb.TokenScope_Node:
		if k.Node.GetNode() == a.selfID() {
			return nil
		}
	case *apppb.TokenScope_Project:
		if k.Project.GetNode() == a.selfID() && a.pathInProject(k.Project.GetDir(), real) {
			return nil
		}
	case *apppb.TokenScope_Session:
		if !allowSession {
			return errTokenScope
		}
		p, local, err := a.sessionOn(k.Session)
		if err != nil || !local {
			return errTokenScope
		}
		if s, ok := a.storedSession(ctx, p.Session.String()); ok && s.GetCwd() != "" && within(realDir(s.GetCwd()), real) {
			return nil
		}
	}
	return errTokenScope
}

func (a *App) pathInProject(projectDir, real string) bool {
	dir := realDir(projectDir)
	if within(dir, real) {
		return true
	}
	main := a.linkedWorktreeMain(real)
	return main != "" && within(dir, main)
}

// authorizeWorktreePath validates both path and the git repository that
// worktree.list / worktree.add will actually operate on, preventing a
// project or session nested inside a larger repository from acting on
// the parent repository while preserving verified linked worktrees.
func (a *App) authorizeWorktreePath(ctx context.Context, scope *apppb.TokenScope, path string, allowSession bool) error {
	if err := a.authorizePath(ctx, scope, path, allowSession); err != nil {
		return err
	}
	switch scope.GetKind().(type) {
	case *apppb.TokenScope_Network, *apppb.TokenScope_Node:
		return nil
	}
	real := resolvedPath(path)
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return nil
	}
	ok, err := gitRepository(ctx, real)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	top, err := gitLine(ctx, real, "rev-parse", "--show-toplevel")
	if err != nil {
		return errTokenScope
	}
	realTop := resolvedPath(top)
	if !a.repoRootAuthorized(ctx, scope, realTop, allowSession) {
		return errTokenScope
	}
	return nil
}

// repoRootAuthorized says whether scope reaches the git repository rooted at
// realTop, including its shared git common directory for project and session
// scopes.
func (a *App) repoRootAuthorized(ctx context.Context, scope *apppb.TokenScope, realTop string, allowSession bool) bool {
	if err := a.authorizePath(ctx, scope, realTop, allowSession); err != nil {
		return false
	}
	var boundary string
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Project:
		boundary = realDir(k.Project.GetDir())
	case *apppb.TokenScope_Session:
		p, local, err := a.sessionOn(k.Session)
		if err != nil || !local {
			return false
		}
		s, ok := a.storedSession(ctx, p.Session.String())
		if !ok || s.GetCwd() == "" {
			return false
		}
		boundary = realDir(s.GetCwd())
	}
	if boundary != "" {
		common, err := gitLine(ctx, realTop, "rev-parse", "--git-common-dir")
		if err != nil {
			return false
		}
		if !filepath.IsAbs(common) {
			common = filepath.Join(realTop, common)
		}
		if !within(boundary, resolvedPath(common)) {
			return false
		}
	}
	return true
}

// resolvedPath resolves symbolic links in path, or in its deepest existing
// ancestor when path does not exist, so symlink escapes cannot probe
// outside a scope.
func resolvedPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	var tail []string
	cur := filepath.Clean(path)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			slices.Reverse(tail)
			return filepath.Join(append([]string{real}, tail...)...)
		}
	}
}

// linkedWorktreeMain returns the resolved main checkout directory if real
// is a verified linked git worktree (or inside one) that has not been added
// as its own separate project, else "".
func (a *App) linkedWorktreeMain(real string) string {
	cur := filepath.Clean(real)
	for {
		if st, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			if st.IsDir() || a.ownProject(cur) {
				return ""
			}
			return verifiedWorktreeMain(cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// verifiedWorktreeMain checks both directions of a linked worktree: its
// .git file points into <main>/.git/worktrees/<name>, and that directory's
// gitdir file points back to cur/.git.
func verifiedWorktreeMain(cur string) string {
	gd := gitDirOf(cur)
	if gd == "" {
		return ""
	}
	gd = realDir(gd)
	worktrees := filepath.Dir(gd)
	dotGit := filepath.Dir(worktrees)
	if filepath.Base(worktrees) != "worktrees" || filepath.Base(dotGit) != ".git" {
		return ""
	}
	main := filepath.Dir(dotGit)
	if st, err := os.Stat(dotGit); err != nil || !st.IsDir() || main == filepath.Clean(cur) {
		return ""
	}
	back, ok := readPointer(filepath.Join(gd, "gitdir"))
	if !ok {
		return ""
	}
	if !filepath.IsAbs(back) {
		back = filepath.Join(gd, back)
	}
	if realDir(filepath.Dir(back)) != realDir(cur) {
		return ""
	}
	return realDir(main)
}
