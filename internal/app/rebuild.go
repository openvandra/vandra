package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxBranch bounds a branch name taken from an agent's records.
const maxBranch = 255

// pastBranch is the branch an agent recorded, if it names one at all.
func pastBranch(b string) string {
	if b == "HEAD" || len(b) > maxBranch || !utf8.ValidString(b) || strings.ContainsAny(b, "\x00\n") {
		return ""
	}
	return b
}

// restore brings back the removed directory of session id before a turn
// of it starts, as a git worktree at the same path so that its agent
// resumes in place; see Session.removed.
func (a *App) restore(ctx context.Context, id string) error {
	// One at a time: each looks for cwd to be free before git fills it.
	a.rebuilding.Lock()
	defer a.rebuilding.Unlock()
	var s *apppb.Session
	var branch string
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		if s, err = loadSession(tx, id); err != nil || s.GetNative() == "" {
			return err
		}
		b, ok, err := tx.Get(history, pastID(s.GetAgent(), s.GetNative()))
		if err != nil || !ok {
			return err
		}
		p := &apppb.PastSession{}
		if err := proto.Unmarshal(b, p); err != nil {
			return err
		}
		branch = p.GetBranch()
		return nil
	})
	if err != nil {
		return err
	}
	cwd := s.GetCwd()
	if err := a.rebuild(ctx, s, branch); err != nil {
		return fmt.Errorf("the session's directory could not be rebuilt: %w", err)
	}
	sp := lookAt(cwd)
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		cur, err := loadSession(tx, id)
		if err != nil || cur.GetCwd() != cwd {
			return err
		}
		cur.Removed = false
		cur.Checkout, cur.Home, err = a.placeIn(tx, sp)
		if err != nil {
			return err
		}
		cur.Branch = ""
		if cur.Checkout != "" {
			cur.Branch = sp.branch
		}
		return saveSession(tx, cur)
	})
	if err == nil {
		a.pokeHistory()
	}
	return err
}

// rebuild adds a worktree at s's cwd, unless a directory is back there:
// on branch if it exists, else on branch made anew from HEAD, or detached
// at HEAD without a branch.
func (a *App) rebuild(ctx context.Context, s *apppb.Session, branch string) error {
	cwd := s.GetCwd()
	if !cleanAbs(cwd) || s.GetScratch() {
		return errors.New("it has no path to rebuild at")
	}
	if st, err := os.Lstat(cwd); err == nil {
		if st.IsDir() {
			return nil
		}
		return errors.New("something other than a directory is at its path")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	repo, err := a.repositoryOf(ctx, s)
	if err != nil {
		return err
	}
	args := []string{"worktree", "add", "--detach", "--", cwd, "HEAD"}
	if branch != "" {
		exists, err := localBranch(ctx, repo, branch)
		if err != nil {
			return err
		}
		if exists {
			args = []string{"worktree", "add", "--", cwd, branch}
		} else {
			args = []string{"worktree", "add", "-b", branch, "--", cwd, "HEAD"}
		}
	}
	// Forgets worktrees whose directories are gone, as cwd's.
	if _, _, err := worktreeGitWrite(ctx, repo, "worktree", "prune"); err != nil {
		return gitFailed(err)
	}
	if _, _, err := worktreeGitWrite(ctx, repo, args...); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && branch != "" {
			return fmt.Errorf("git could not check out branch %q there; it may be checked out elsewhere", branch)
		}
		return gitFailed(err)
	}
	return nil
}

func gitFailed(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("git took too long")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return errors.New("git could not add a worktree there")
	}
	return fmt.Errorf("git: %w", err)
}

// repositoryOf finds an existing directory in the repository s's cwd was
// in: the nearest directory above cwd that exists, or the checkout the
// Node recorded for s where cwd was one of the Node's own worktrees. cwd
// must be inside the repository's work tree or the Node's worktrees.
func (a *App) repositoryOf(ctx context.Context, s *apppb.Session) (string, error) {
	cwd, recorded := s.GetCwd(), s.GetCheckout()
	above := filepath.Dir(cwd)
	for {
		if _, err := os.Lstat(above); err == nil || filepath.Dir(above) == above {
			break
		}
		above = filepath.Dir(above)
	}
	if dirExists(above) {
		top, main, ok, err := gitCheckouts(ctx, above)
		if err != nil {
			return "", gitFailed(err)
		}
		real, rerr := filepath.EvalSymlinks(above)
		rel, _ := filepath.Rel(above, cwd)
		if ok && rerr == nil && within(top, filepath.Join(real, rel)) && (recorded == "" || sameDir(main, recorded)) {
			return above, nil
		}
	}
	if wt, err := filepath.Abs(a.Worktrees); recorded != "" && a.Worktrees != "" && err == nil && within(wt, cwd) && dirExists(recorded) {
		_, main, ok, err := gitCheckouts(ctx, recorded)
		if err != nil {
			return "", gitFailed(err)
		}
		if ok && sameDir(main, recorded) {
			return recorded, nil
		}
	}
	return "", errors.New("it was in no known git repository")
}

// gitCheckouts answers with the work tree dir is in and its repository's
// main checkout; ok is false for a directory in no work tree.
func gitCheckouts(ctx context.Context, dir string) (top, main string, ok bool, err error) {
	b, partial, err := worktreeGit(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 128 {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if partial || len(lines) != 2 || filepath.Base(lines[1]) != ".git" {
		// A bare repository has no main checkout.
		return "", "", false, nil
	}
	return filepath.Clean(lines[0]), filepath.Dir(filepath.Clean(lines[1])), true, nil
}

// localBranch reports whether branch, a name git takes for one, is a
// local branch of the repository dir is in.
func localBranch(ctx context.Context, dir, branch string) (bool, error) {
	invalidName := fmt.Errorf("its branch %q is not a valid name", branch)
	if strings.HasPrefix(branch, "-") {
		return false, invalidName
	}
	b, partial, err := worktreeGit(ctx, dir, "check-ref-format", "--branch", branch)
	var exit *exec.ExitError
	if errors.As(err, &exit) || partial || err == nil && strings.TrimSuffix(string(b), "\n") != branch {
		return false, invalidName
	}
	if err != nil {
		return false, gitFailed(err)
	}
	_, _, err = worktreeGit(ctx, dir, "show-ref", "--verify", "--quiet", "--", "refs/heads/"+branch)
	if err == nil {
		return true, nil
	}
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, gitFailed(err)
}

// within reports whether path is dir or inside it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// sameDir reports whether x and y name one directory, through symbolic
// links.
func sameDir(x, y string) bool {
	rx, err := filepath.EvalSymlinks(x)
	if err != nil {
		return false
	}
	ry, err := filepath.EvalSymlinks(y)
	return err == nil && ry == rx
}
