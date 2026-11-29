//go:build !windows

package main

import "errors"

// parentGone is for the scheduled task, on Windows only: launchd and
// systemd start the Node again themselves.
func parentGone() (<-chan struct{}, error) {
	return nil, errors.New("vandra service run is for Windows")
}
