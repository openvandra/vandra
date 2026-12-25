package main

import (
	"errors"
	"time"
)

// Kill requests termination. Only Wait confirms the old Node has released
// its state directory and listener, so give it a bounded time to finish.
func waitForNodeExit(done <-chan struct{}, kill func() error) bool {
	select {
	case <-done:
		return true
	case <-time.After(8 * time.Second):
		_ = kill()
	}
	select {
	case <-done:
		return true
	case <-time.After(2 * time.Second):
		return false
	}
}

func checkVersion(current, next uint64) error {
	if next == 0 || current == 0 {
		return errors.New("the release version could not be verified")
	}
	if next <= current {
		return errors.New("the replacement is the same version or older")
	}
	return nil
}
