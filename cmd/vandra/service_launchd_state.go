package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/openvandra/vandra/internal/node"
)

const (
	launchdStateFile     = "launchd-state.json"
	launchdMaxFailures   = 5
	launchdHealthyWindow = 60 * time.Second
)

const (
	failurePortConflict = "port_conflict"
	failureDirBusy      = "dir_busy"
	failureBadDir       = "bad_dir"
	failureCrashed      = "crashed"
)

type launchdRunState struct {
	Version             string    `json:"version,omitempty"`
	Dir                 string    `json:"dir,omitempty"`
	Listen              string    `json:"listen,omitempty"`
	ConsecutiveFailures int       `json:"consecutive_failures"`
	LastFailureAt       time.Time `json:"last_failure_at,omitempty"`
	LastFailureKind     string    `json:"last_failure_kind,omitempty"`
	LastFailureError    string    `json:"last_failure_error,omitempty"`
	StoppedForFailures  bool      `json:"stopped_for_failures,omitempty"`
}

// launchdGuard tracks rapid startup failures when the Node runs under launchd
// so repeated failures record diagnostics and exit 0 once the limit is reached,
// halting KeepAlive.SuccessfulExit=false restart loops.
type launchdGuard struct {
	path          string
	version       string
	dir           string
	listen        string
	maxFailures   int
	healthyWindow time.Duration
	now           func() time.Time
	startedAt     time.Time
}

func newLaunchdGuard(path, version, dir, listen string) *launchdGuard {
	now := time.Now
	return &launchdGuard{
		path:          path,
		version:       version,
		dir:           dir,
		listen:        listen,
		maxFailures:   launchdMaxFailures,
		healthyWindow: launchdHealthyWindow,
		now:           now,
		startedAt:     now(),
	}
}

func (g *launchdGuard) onReady() {
	if g == nil || g.path == "" {
		return
	}
	st, ok := readLaunchdRunState(g.path)
	if !ok {
		return
	}
	st.LastFailureKind = ""
	st.LastFailureError = ""
	st.StoppedForFailures = false
	_ = writeLaunchdRunState(g.path, st)
}

func (g *launchdGuard) finish(err error) (stopRestart bool, st launchdRunState) {
	if g == nil || g.path == "" {
		return false, launchdRunState{}
	}
	if err == nil {
		_ = os.Remove(g.path)
		return false, launchdRunState{}
	}
	prev, _ := readLaunchdRunState(g.path)
	now := g.now()
	failures := prev.ConsecutiveFailures + 1
	if now.Sub(g.startedAt) >= g.healthyWindow {
		failures = 1
	}
	limit := g.maxFailures
	if limit <= 0 {
		limit = launchdMaxFailures
	}
	st = launchdRunState{
		Version:             g.version,
		Dir:                 g.dir,
		Listen:              g.listen,
		ConsecutiveFailures: failures,
		LastFailureAt:       now.UTC(),
		LastFailureKind:     classifyNodeFailure(err),
		LastFailureError:    err.Error(),
		StoppedForFailures:  failures >= limit,
	}
	_ = writeLaunchdRunState(g.path, st)
	return st.StoppedForFailures, st
}

func classifyNodeFailure(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case errors.Is(err, syscall.EADDRINUSE) || strings.Contains(lower, "address already in use"):
		return failurePortConflict
	case errors.Is(err, node.ErrDirLocked) || errors.Is(err, node.ErrLegacyOwner):
		return failureDirBusy
	case errors.Is(err, node.ErrInvalidDir) || errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) ||
		strings.Contains(lower, "too long a path for the control socket") ||
		strings.Contains(lower, "state directory"):
		return failureBadDir
	default:
		return failureCrashed
	}
}

func readLaunchdRunState(path string) (launchdRunState, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return launchdRunState{}, false
	}
	var st launchdRunState
	if json.Unmarshal(b, &st) != nil {
		return launchdRunState{}, false
	}
	return st, true
}

func writeLaunchdRunState(path string, st launchdRunState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".launchd-state-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
