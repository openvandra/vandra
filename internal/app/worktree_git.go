package app

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/hidden"
)

const (
	gitTimeout   = 30 * time.Second
	maxGitOutput = 1 << 20
)

// worktreeGit bounds both the time and stdout of one git invocation. Stderr
// is discarded; a cut listing keeps only its complete records.
func worktreeGit(ctx context.Context, dir string, args ...string) ([]byte, bool, error) {
	return gitWith(ctx, dir, nil, args...)
}

// gitWith is worktreeGit with env added to the Node's environment.
func gitWith(ctx context.Context, dir string, env []string, args ...string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := hidden.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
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
