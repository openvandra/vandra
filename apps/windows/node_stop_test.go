package main

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestNodeHandoffWaitsForExitAfterKill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		if !waitForNodeExit(done, func() error {
			go func() {
				time.Sleep(250 * time.Millisecond)
				close(done)
			}()
			return nil
		}) {
			t.Fatal("the old Node exited but handoff failed")
		}
		select {
		case <-done:
		default:
			t.Fatal("handoff while the old Node still owns the directory")
		}
	})
}

func TestNodeHandoffRequiresConfirmedExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		if waitForNodeExit(done, func() error { return nil }) {
			t.Fatal("handed off without observing exit")
		}
		close(done)
		if !waitForNodeExit(done, func() error {
			t.Fatal("killed an exited Node")
			return nil
		}) {
			t.Fatal("normal exit blocked handoff")
		}
	})
}
