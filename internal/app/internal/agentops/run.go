package agentops

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// Spec is an installer to run: argv run directly, never through a shell,
// in Dir with Env alone, as the Node's user.
type Spec struct {
	Argv      []string
	Env       []string
	Dir       string
	RawOutput bool
}

// Failure is why an installer did not succeed, by AgentOperationError
// code.
type Failure struct {
	Code     string
	Message  string
	ExitCode *int
}

func (f *Failure) Error() string { return f.Code + ": " + f.Message }

// Run runs s until it exits, Timeout passes or ctx ends, writing its
// output, without terminal controls, to out. A run stopped is sent a
// signal to end, its whole process tree, and killed after KillAfter.
// It fails with a *Failure: "exited", "timeout", "canceled",
// "not_found" (the program is not there) or "unsupported" (a batch file
// that cannot be run without cmd.exe).
func Run(ctx context.Context, s Spec, out io.Writer) error {
	return RunFor(ctx, s, out, Timeout)
}

// RunFor is Run with a caller-selected timeout.
func RunFor(ctx context.Context, s Spec, out io.Writer, timeout time.Duration) error {
	return run(ctx, s, out, timeout, KillAfter)
}

func run(ctx context.Context, s Spec, out io.Writer, timeout, killAfter time.Duration) error {
	if len(s.Argv) == 0 {
		return &Failure{Code: "not_found", Message: "nothing to run"}
	}
	argv, err := agentprocess.Argv(s.Argv)
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return &Failure{Code: "not_found", Message: s.Argv[0] + " is not installed"}
	} else if err != nil {
		return &Failure{Code: "unsupported", Message: err.Error()}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = s.Dir, s.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	if !s.RawOutput {
		out = &cleaner{w: out}
	}
	cmd.Stdout, cmd.Stderr = out, out
	group(cmd, killAfter)
	err = cmd.Run()
	switch {
	case err == nil:
		return nil
	case errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		return &Failure{Code: "timeout", Message: "the installer ran for over " + timeout.String()}
	case ctx.Err() != nil:
		return &Failure{Code: "canceled", Message: "the installer was stopped"}
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return &Failure{Code: "not_found", Message: s.Argv[0] + " is not installed"}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code := exit.ExitCode()
		return &Failure{Code: "exited", Message: exit.Error(), ExitCode: &code}
	}
	return &Failure{Code: "exited", Message: err.Error()}
}
