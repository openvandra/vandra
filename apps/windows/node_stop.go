package main

import "time"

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
