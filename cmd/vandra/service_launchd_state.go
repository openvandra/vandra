package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// launchdGuard records each launchd startup attempt before initialization
// begins and clears the counter once the Node has been ready for healthyWindow.
// Early errors, panics, signal kills, and unwritable state files all bound
// restarts by exiting 0 so KeepAlive.SuccessfulExit=false stops relaunching.
type launchdGuard struct {
	mu            sync.Mutex
	path          string
	version       string
	dir           string
	listen        string
	maxFailures   int
	healthyWindow time.Duration
	now           func() time.Time
	afterFunc     func(time.Duration, func()) func()

	attempts  int
	readyAt   time.Time
	healthy   bool
	stopTimer func()
}

func newLaunchdGuard(path, version, dir, listen string) *launchdGuard {
	return &launchdGuard{
		path:          path,
		version:       version,
		dir:           dir,
		listen:        listen,
		maxFailures:   launchdMaxFailures,
		healthyWindow: launchdHealthyWindow,
		now:           time.Now,
		afterFunc: func(d time.Duration, fn func()) func() {
			t := time.AfterFunc(d, fn)
			return func() { t.Stop() }
		},
	}
}

type scannedNodeFlags struct {
	dir      string
	listen   string
	log      string
	tethered bool
}

// scanNodeFlags parses raw `vandra node` arguments without failing on unknown
// flags, skipping values of value-taking flags so an argument value like
// `--network-name --stdin-tether` is not misread as a boolean switch.
func scanNodeFlags(args []string) scannedNodeFlags {
	var out scannedNodeFlags
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			continue
		}
		trimmed := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		name, val, hasEq := strings.Cut(trimmed, "=")
		switch name {
		case "lan", "lan-api", "exit", "invite", "witness", "stdin-tether":
			if name == "stdin-tether" {
				out.tethered = !hasEq || val == "true" || val == "1" || val == "t" || val == "T" || val == "TRUE" || val == "True"
			}
			continue
		}
		if !hasEq {
			if i+1 >= len(args) {
				break
			}
			i++
			val = args[i]
		}
		switch name {
		case "dir":
			out.dir = val
		case "listen":
			out.listen = val
		case "log":
			out.log = val
		}
	}
	return out
}

func launchdStatePath(args []string) string {
	if logPath := scanNodeFlags(args).log; logPath != "" {
		return filepath.Join(filepath.Dir(logPath), launchdStateFile)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Logs", "Vandra", launchdStateFile)
}

func defaultLaunchdPlistPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")
}

// detectLaunchdService recognizes a Node started by launchd both via the
// explicit VANDRA_SERVICE=launchd marker and, for legacy plists upgraded in
// place, via launchd's XPC_SERVICE_NAME matching vandra.node together with a
// matching installed plist directory.
func detectLaunchdService(args []string, getenv func(string) string, plistPath string) bool {
	if getenv(serviceMarker) == "launchd" {
		return true
	}
	scanned := scanNodeFlags(args)
	if getenv("XPC_SERVICE_NAME") != serviceLabel || scanned.tethered || plistPath == "" {
		return false
	}
	data, err := os.ReadFile(plistPath)
	if err != nil {
		return false
	}
	plist, err := parseLaunchdPlist(data)
	if err != nil || plist.Label != serviceLabel || plist.Dir == "" {
		return false
	}
	dir := scanned.dir
	if dir == "" {
		dir = defaultDir()
	}
	return sameResolvedPath(plist.Dir, dir)
}

// runWithLaunchdGuard accounts for a launchd startup attempt before fn runs and
// only clears the failure counter when fn returns nil normally; panics leave the
// pre-attempt count on disk so repeated panics hit the restart limit.
func runWithLaunchdGuard(guard *launchdGuard, report func(string, error), fn func() error) (retErr error) {
	if guard == nil {
		return fn()
	}
	if stopRestart, st, err := guard.begin(); stopRestart {
		if err != nil {
			report("stopping automatic launchd restarts", err)
		} else {
			report(fmt.Sprintf("stopping automatic launchd restarts after %d consecutive failures", st.ConsecutiveFailures), nil)
		}
		return nil
	}
	returned := false
	defer func() {
		if !returned {
			return
		}
		stopRestart, st, persistErr := guard.finish(retErr)
		if !stopRestart {
			return
		}
		if persistErr != nil {
			report("stopping automatic launchd restarts because failure count could not be persisted", persistErr)
		} else {
			report(fmt.Sprintf("stopping automatic launchd restarts after %d consecutive failures (%s)", st.ConsecutiveFailures, st.LastFailureKind), retErr)
		}
		retErr = nil
	}()
	retErr = fn()
	returned = true
	return retErr
}

func (g *launchdGuard) limit() int {
	if g.maxFailures > 0 {
		return g.maxFailures
	}
	return launchdMaxFailures
}

func (g *launchdGuard) window() time.Duration {
	if g.healthyWindow > 0 {
		return g.healthyWindow
	}
	return launchdHealthyWindow
}

func (g *launchdGuard) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *launchdGuard) updateMeta(dir, listen string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if dir != "" {
		g.dir = dir
	}
	if listen != "" {
		g.listen = listen
	}
}

// begin accounts for this startup attempt on disk before Node initialization.
// If previous attempts already reached the limit or the state file cannot be
// read/written, it signals the caller to exit 0 and stop automatic restarts.
func (g *launchdGuard) begin() (stopRestart bool, st launchdRunState, err error) {
	if g == nil || g.path == "" {
		return true, launchdRunState{}, errors.New("launchd state path unavailable")
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	prev, readErr := readLaunchdRunStateStrict(g.path)
	if readErr != nil {
		return true, launchdRunState{}, fmt.Errorf("cannot read launchd state %s: %w", g.path, readErr)
	}
	limit := g.limit()
	if prev.ConsecutiveFailures >= limit {
		prev.StoppedForFailures = true
		_ = writeLaunchdRunState(g.path, prev)
		return true, prev, nil
	}
	attempts := prev.ConsecutiveFailures + 1
	st = launchdRunState{
		Version:             g.version,
		Dir:                 g.dir,
		Listen:              g.listen,
		ConsecutiveFailures: attempts,
		LastFailureAt:       g.clock().UTC(),
		LastFailureKind:     failureCrashed,
		LastFailureError:    "process exited before becoming ready",
	}
	if writeErr := writeLaunchdRunState(g.path, st); writeErr != nil {
		return true, st, fmt.Errorf("cannot persist launchd failure count at %s: %w", g.path, writeErr)
	}
	g.attempts = attempts
	return false, st, nil
}

func (g *launchdGuard) onReady() {
	if g == nil || g.path == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.readyAt = g.clock()
	if g.attempts > 0 {
		_ = writeLaunchdRunState(g.path, launchdRunState{
			Version:             g.version,
			Dir:                 g.dir,
			Listen:              g.listen,
			ConsecutiveFailures: g.attempts,
		})
	}
	if g.stopTimer != nil {
		g.stopTimer()
		g.stopTimer = nil
	}
	after := g.afterFunc
	if after == nil {
		after = func(d time.Duration, fn func()) func() {
			t := time.AfterFunc(d, fn)
			return func() { t.Stop() }
		}
	}
	g.stopTimer = after(g.window(), g.markHealthy)
}

func (g *launchdGuard) markHealthy() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopTimer == nil {
		return
	}
	g.stopTimer = nil
	g.healthy = true
	g.attempts = 0
	_ = os.Remove(g.path)
}

func (g *launchdGuard) finish(err error) (stopRestart bool, st launchdRunState, persistErr error) {
	if g == nil || g.path == "" {
		return false, launchdRunState{}, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.stopTimer != nil {
		g.stopTimer()
		g.stopTimer = nil
	}
	if err == nil {
		_ = os.Remove(g.path)
		return false, launchdRunState{}, nil
	}
	now := g.clock()
	var failures int
	switch {
	case g.healthy || (!g.readyAt.IsZero() && now.Sub(g.readyAt) >= g.window()):
		failures = 1
	case g.attempts > 0:
		failures = g.attempts
	default:
		prev, readErr := readLaunchdRunStateStrict(g.path)
		if readErr != nil {
			return true, launchdRunState{}, fmt.Errorf("cannot read launchd state %s: %w", g.path, readErr)
		}
		failures = prev.ConsecutiveFailures + 1
	}
	st = launchdRunState{
		Version:             g.version,
		Dir:                 g.dir,
		Listen:              g.listen,
		ConsecutiveFailures: failures,
		LastFailureAt:       now.UTC(),
		LastFailureKind:     classifyNodeFailure(err),
		LastFailureError:    err.Error(),
		StoppedForFailures:  failures >= g.limit(),
	}
	if writeErr := writeLaunchdRunState(g.path, st); writeErr != nil {
		return true, st, fmt.Errorf("cannot persist launchd failure count at %s: %w", g.path, writeErr)
	}
	return st.StoppedForFailures, st, nil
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

func readLaunchdRunStateStrict(path string) (launchdRunState, error) {
	b, _, err := readRegularFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return launchdRunState{}, nil
		}
		return launchdRunState{}, err
	}
	var st launchdRunState
	if err := json.Unmarshal(b, &st); err != nil {
		return launchdRunState{}, err
	}
	return st, nil
}

func readLaunchdRunState(path string) (launchdRunState, bool) {
	b, _, err := readRegularFile(path)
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
