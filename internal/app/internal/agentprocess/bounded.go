package agentprocess

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"time"
)

var (
	// ErrTimeout and ErrFlood say a command Bounded ran took too long or
	// said too much.
	ErrTimeout = errors.New("took too long")
	ErrFlood   = errors.New("said too much")
)

// Bounded runs cmd alone, with what it starts, for at most timeout, keeping at
// most limit bytes of its output; it is stopped once it says more. Its
// stderr is kept with stdout only with stderr.
func Bounded(ctx context.Context, cmd *exec.Cmd, stderr bool, timeout time.Duration, limit int) ([]byte, error) {
	out := &capped{limit: limit, over: make(chan struct{})}
	// No input: stdin is the null device.
	cmd.Stdin = nil
	cmd.Stdout = out
	if stderr {
		cmd.Stderr = out
	}
	cmd.WaitDelay = time.Second
	kill, err := startAlone(cmd)
	if err != nil {
		return nil, err
	}
	var waited error
	done := make(chan struct{})
	go func() { waited = cmd.Wait(); close(done) }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		err = waited
	case <-timer.C:
		err = ErrTimeout
	case <-out.over:
		err = ErrFlood
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err == nil && out.flooded() {
		err = ErrFlood
	}
	// Stopping the tree after it ended takes what it left running too, and
	// on Windows lets go of its job.
	kill()
	if err != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		return nil, err
	}
	return out.bytes(), nil
}

// capped keeps up to limit bytes and closes over once more is written.
type capped struct {
	mu    sync.Mutex
	buf   []byte
	limit int
	over  chan struct{}
	shut  bool
}

func (c *capped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.buf)+len(p) > c.limit {
		if !c.shut {
			c.shut = true
			close(c.over)
		}
		return len(p), nil
	}
	c.buf = append(c.buf, p...)
	return len(p), nil
}

func (c *capped) flooded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.shut
}

func (c *capped) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.buf...)
}
