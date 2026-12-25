package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/openvandra/vandra/apps/windows/relaunch"
)

// serviceRestart is how long a Node that failed waits to be started again.
const serviceRestart = 10 * time.Second

// supervised is a Node supervise started: wait returns its exit status
// once it exits, stop ends it.
type supervised struct {
	wait func() int
	stop func()
}

// supervise keeps a Node running until gone closes, when it stops it:
// started again at once when it exits for an update, after serviceRestart
// when it fails, and not when it exits as asked to.
func supervise(start func() (supervised, error), gone <-chan struct{}, after func(time.Duration) <-chan time.Time) error {
	for {
		n, err := start()
		if err != nil {
			return err
		}
		exited := make(chan int, 1)
		go func() { exited <- n.wait() }()
		var status int
		select {
		case status = <-exited:
		case <-gone:
			n.stop()
			<-exited
			return nil
		}
		switch status {
		case 0:
			return nil
		case updatedStatus:
			continue
		}
		select {
		case <-after(serviceRestart):
		case <-gone:
			return nil
		}
	}
}

// runSupervised runs `vandra node args…` as the scheduled task's: it ends,
// the Node with it, once the task's process does. What the Node writes
// outside its log goes beside it.
func runSupervised(args []string) error {
	gone, err := parentGone()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var out *logFile
	if i := slices.Index(args, "--log"); i >= 0 && i+1 < len(args) {
		if out, err = openLog(filepath.Join(filepath.Dir(args[i+1]), "service.log"), maxLog); err != nil {
			return err
		}
	}
	start := func() (supervised, error) {
		// The path the update writes, not this process's: it may be the
		// build before.
		cmd := exec.Command(exe, args...)
		cmd.Env = append(relaunch.Environment(os.Getenv), serviceMarker+"=schtasks")
		if out != nil {
			cmd.Stdout, cmd.Stderr = out, out
		}
		if err := cmd.Start(); err != nil {
			return supervised{}, err
		}
		return supervised{
			wait: func() int {
				err := cmd.Wait()
				if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
					return ee.ExitCode()
				}
				if err != nil {
					return 1
				}
				return 0
			},
			stop: func() { _ = cmd.Process.Kill() },
		}, nil
	}
	return supervise(start, gone, time.After)
}
