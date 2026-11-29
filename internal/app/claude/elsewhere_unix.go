//go:build unix

package claude

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// endProcess asks the process pid, started at start, to end, and kills it
// if it has not within takeOverWait. One that is no longer that process
// has ended.
func endProcess(ctx context.Context, pid int, start time.Time) error {
	same := func() bool {
		p, ok := processInfo(pid)
		d := p.start.Sub(start)
		return ok && d >= -time.Second && d <= time.Second
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if !same() {
			return nil
		}
		if err := syscall.Kill(pid, sig); err != nil {
			return nil
		}
		deadline := time.Now().Add(takeOverWait)
		for same() && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	if same() {
		return errors.New("claude: the process running the session did not end")
	}
	return nil
}
