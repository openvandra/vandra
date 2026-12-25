package app

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/safegit"
)

const (
	gitTimeout   = 30 * time.Second
	maxGitOutput = 1 << 20
)

// worktreeGit bounds both the time and stdout of one git invocation. Stderr
// is discarded; a cut listing keeps only its complete records. The
// repository's own configuration never makes it run a program.
func worktreeGit(ctx context.Context, dir string, args ...string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	r, err := safegit.Open(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	return runGit(ctx, r, args...)
}

// worktreeGitWrite is worktreeGit for a command that changes the
// repository, refused when its configuration could change meanwhile.
func worktreeGitWrite(ctx context.Context, dir string, args ...string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	r, err := safegit.Open(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	if err := r.CheckWrite(ctx); err != nil {
		return nil, false, err
	}
	return runGit(ctx, r, args...)
}

// GitPath finds and keeps the git the Node runs; see safegit.Path.
func GitPath() (string, error) { return safegit.Path() }

func runGit(ctx context.Context, r *safegit.Repo, args ...string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := r.Command(ctx, args...)
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	stop := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer stop()
	b, err := io.ReadAll(io.LimitReader(stdout, maxGitOutput+1))
	partial := len(b) > maxGitOutput
	if partial || err != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil {
		return nil, false, err
	}
	if partial {
		return b[:maxGitOutput], true, nil
	}
	return b, false, waitErr
}

func gitRepository(ctx context.Context, dir string) (bool, error) {
	_, partial, err := worktreeGit(ctx, dir, "rev-parse", "--git-dir")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 128 {
		return false, nil
	}
	if partial {
		return false, errors.New("git repository path exceeds the output limit")
	}
	return err == nil, err
}
