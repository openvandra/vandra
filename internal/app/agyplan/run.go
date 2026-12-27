package agyplan

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// maxOutput bounds what is read of agy's output; its usage is a few KiB.
const maxOutput = 256 << 10

var (
	errMissing  = errors.New("agy is not there to run")
	errTimeout  = errors.New("agy took too long")
	errExit     = errors.New("agy failed")
	errTooLarge = errors.New("agy wrote too much")
)

// capped keeps what is written up to a bound, refusing the rest.
type capped struct {
	buf  bytes.Buffer
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > maxOutput {
		c.over = true
		return 0, errTooLarge
	}
	return c.buf.Write(p)
}

// run asks agy for usage, never through a shell, in dir with env (nil
// the plugin's), and returns its standard output; it and what it started
// are killed when ctx ends. Its standard error is discarded.
func run(ctx context.Context, path, dir string, env []string, extraFiles []*os.File) ([]byte, error) {
	cmd, err := agentprocess.Command(path, "usage", "--json")
	if err != nil {
		return nil, errMissing
	}
	out := &capped{}
	cmd.Dir, cmd.Env, cmd.Stdout = dir, env, out
	cmd.ExtraFiles = extraFiles
	// Something it started that keeps its output open does not hold the run.
	cmd.WaitDelay = time.Second
	// Linux ties agy to the thread that starts it: held to this goroutine
	// until agy has ended, that thread lives as long as the plugin does.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tree, err := agentprocess.StartTied(cmd)
	if err != nil {
		return nil, errMissing
	}
	// What it started ends with it; on Windows this also lets go of its job.
	defer tree.Kill()
	stop := context.AfterFunc(ctx, tree.Kill)
	err = cmd.Wait()
	if !stop() {
		return nil, errTimeout
	}
	if out.over {
		return nil, errTooLarge
	}
	if err != nil {
		return nil, errExit
	}
	return out.buf.Bytes(), nil
}
