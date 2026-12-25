package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/node"
)

// errUpdated ends a Node that installed a release, as a restart does, so
// that agents carry on with their turns for the new build to follow.
var errUpdated = fmt.Errorf("%w to run an installed update", app.ErrDetached)

// updatedStatus is the status a Node ends with to have its service start
// the installed build.
const updatedStatus = 75

// updateConfig is how the Node gets to run a release it installed: the
// app relaunches when the Node is tethered to it, systemd or the
// scheduled task's `vandra service run` when the Node runs as their
// service; otherwise a person restarts it.
func updateConfig(args []string, tethered bool, stop context.CancelCauseFunc) *node.UpdateConfig {
	cfg := &node.UpdateConfig{Version: buildVersion(), Args: args, Manifest: os.Getenv("VANDRA_UPDATE_MANIFEST"), Detach: func() { stop(app.ErrDetached) }}
	switch runtime.GOOS {
	case "darwin":
		cfg.Relaunched = tethered
	case "linux":
		if os.Getenv(serviceMarker) == "systemd" {
			cfg.Restart = func() { stop(errUpdated) }
		}
	case "windows":
		cfg.Relaunched = tethered
		if os.Getenv(serviceMarker) == "schtasks" {
			cfg.Restart = func() { stop(errUpdated) }
		}
	}
	return cfg
}

// updatedExit is the error a Node that stopped for an update ends with.
func updatedExit(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); err == nil && errors.Is(cause, errUpdated) {
		return &exitError{status: updatedStatus, err: cause}
	}
	return err
}
