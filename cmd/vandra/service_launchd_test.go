//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/node"
)

func makeLaunchdTestService(t *testing.T, dataDir string) *launchdService {
	t.Helper()
	root := t.TempDir()
	s := &service{
		exe:  "/opt/vandra/vandra",
		args: []string{"node", "--dir", dataDir, "--listen", "127.0.0.1:7878", "--agents", "auto", "--invite=false"},
		env:  serviceEnv(env{"PATH": "/usr/bin", "HOME": root}.get),
		logs: filepath.Join(root, "Logs"),
		command: func(name string, args ...string) ([]byte, error) {
			return nil, errors.New("not configured")
		},
	}
	l := &launchdService{
		service: s,
		plist:   filepath.Join(root, "LaunchAgents", serviceLabel+".plist"),
		domain:  "gui/501",
		probeHealth: func(string) (node.HealthInfo, error) {
			return node.HealthInfo{}, errors.New("not running")
		},
		probePort: func(string) bool { return false },
	}
	s.backend = l
	return l
}

func installFakePlist(t *testing.T, l *launchdService) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(l.plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(l.logs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.plist, l.definition(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchdStatusDistinguishesAllStates(t *testing.T) {
	shortBase, err := os.MkdirTemp("/tmp", "vs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortBase) })
	dataDir := filepath.Join(shortBase, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Run("not installed", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("Could not find service"), errors.New("exit 113")
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		got, err := l.status()
		if err != nil || got != "not installed" {
			t.Fatalf("status = %q, %v", got, err)
		}
	})

	t.Run("disabled by system", func(t *testing.T) {
		for _, marker := range []string{"disabled", "true"} {
			l := makeLaunchdTestService(t, dataDir)
			installFakePlist(t, l)
			l.command = func(name string, args ...string) ([]byte, error) {
				if args[0] == "print" {
					return []byte("Could not find service"), errors.New("exit 113")
				}
				return []byte("disabled services = {\n\t\"vandra.node\" => " + marker + "\n}\n"), nil
			}
			got, err := l.status()
			if err != nil || !strings.HasPrefix(got, "disabled:") {
				t.Fatalf("marker %q: status = %q, %v", marker, got, err)
			}
		}
	})

	t.Run("running with version and data dir", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = running\npid = 4321\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{
				Status: "ok", Runner: node.RunnerService, Service: "launchd",
				PID: 4321, Version: "0.9.5", Dir: dir, Listen: "127.0.0.1:7878",
			}, nil
		}
		got, err := l.status()
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"running", "pid 4321", "version 0.9.5", "dir " + dataDir} {
			if !strings.Contains(got, want) {
				t.Fatalf("status %q missing %q", got, want)
			}
		}
		l.asJSON = true
		raw, err := l.status()
		if err != nil {
			t.Fatal(err)
		}
		var st launchdStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		if st.State != "running" || st.PID != 4321 || st.Version != "0.9.5" || st.Dir != dataDir {
			t.Fatalf("json status = %+v", st)
		}
	})

	t.Run("crash loop from state file", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = not running\nruns = 5\nlast exit code = 0\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		if err := writeLaunchdRunState(filepath.Join(l.logs, launchdStateFile), launchdRunState{
			Dir: dataDir, Listen: "127.0.0.1:7878",
			ConsecutiveFailures: 5, LastFailureKind: failureCrashed,
			LastFailureError: "corrupt db", StoppedForFailures: true,
		}); err != nil {
			t.Fatal(err)
		}
		got, err := l.status()
		if err != nil || !strings.HasPrefix(got, "crash loop:") || !strings.Contains(got, "stopped after 5") {
			t.Fatalf("status = %q, %v", got, err)
		}
	})

	t.Run("port conflict from live probe and historical freed port", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = waiting\nlast exit code = 1\nruns = 3\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		if err := writeLaunchdRunState(filepath.Join(l.logs, launchdStateFile), launchdRunState{
			Dir: dataDir, Listen: "127.0.0.1:7878",
			ConsecutiveFailures: 3, LastFailureKind: failurePortConflict,
			LastFailureError: "listen tcp 127.0.0.1:7878: bind: address already in use",
		}); err != nil {
			t.Fatal(err)
		}
		// While the port is still occupied, state is "port conflict".
		l.probePort = func(addr string) bool { return addr == "127.0.0.1:7878" }
		got, err := l.status()
		if err != nil || !strings.HasPrefix(got, "port conflict:") {
			t.Fatalf("live port conflict: status = %q, %v", got, err)
		}

		// Without state file, live port probe still detects conflict.
		_ = os.Remove(filepath.Join(l.logs, launchdStateFile))
		got, err = l.status()
		if err != nil || !strings.HasPrefix(got, "port conflict:") {
			t.Fatalf("probe port conflict: status = %q, %v", got, err)
		}
	})

	t.Run("symlinked definition of a running job", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		target := filepath.Join(t.TempDir(), "elsewhere.plist")
		if err := os.Rename(l.plist, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, l.plist); err != nil {
			t.Fatal(err)
		}
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = running\npid = 4321\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		got, err := l.status()
		if err != nil || !strings.HasPrefix(got, "wrong directory") || !strings.Contains(got, "symlink") {
			t.Fatalf("status = %q, %v", got, err)
		}
	})

	t.Run("wrong directory", func(t *testing.T) {
		// Missing directory
		missingDir := filepath.Join(shortBase, "missing")
		l := makeLaunchdTestService(t, missingDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = waiting\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		got, err := l.status()
		if err != nil || !strings.HasPrefix(got, "wrong directory:") {
			t.Fatalf("missing dir: status = %q, %v", got, err)
		}

		// Expected directory mismatch
		l2 := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l2)
		l2.expectedDir = filepath.Join(shortBase, "other")
		l2.command = l.command
		got, err = l2.status()
		if err != nil || !strings.HasPrefix(got, "wrong directory:") || !strings.Contains(got, "expected") {
			t.Fatalf("mismatch dir: status = %q, %v", got, err)
		}

		// Running Node reports a different directory
		l3 := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l3)
		l3.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = running\npid = 99\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l3.probeHealth = func(string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 99, Dir: filepath.Join(shortBase, "elsewhere")}, nil
		}
		got, err = l3.status()
		if err != nil || !strings.HasPrefix(got, "wrong directory:") {
			t.Fatalf("running dir mismatch: status = %q, %v", got, err)
		}
	})
}

func TestLaunchdRepeatedInstallAndRollback(t *testing.T) {
	l := makeLaunchdTestService(t, "/fake/state")
	failBootstrap := false
	l.command = func(name string, args ...string) ([]byte, error) {
		if args[0] == "bootstrap" && failBootstrap {
			return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit 5")
		}
		return nil, nil
	}
	// Seed a stale crash-loop state that reinstall must clear.
	statePath := filepath.Join(l.logs, launchdStateFile)
	if err := writeLaunchdRunState(statePath, launchdRunState{ConsecutiveFailures: 5, StoppedForFailures: true}); err != nil {
		t.Fatal(err)
	}
	if err := l.install(); err != nil {
		t.Fatalf("first install: %v", err)
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("crash state not cleared on install: %v", err)
	}
	firstPlist, err := os.ReadFile(l.plist)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(firstPlist), "<key>VANDRA_SERVICE</key>\n\t\t<string>launchd</string>") {
		t.Fatalf("plist missing VANDRA_SERVICE=launchd:\n%s", firstPlist)
	}
	// Repeated install with updated argument succeeds safely.
	l.args = []string{"node", "--dir", "/fake/state", "--listen", "127.0.0.1:7879", "--invite=false"}
	if err := l.install(); err != nil {
		t.Fatalf("second install: %v", err)
	}
	secondPlist, err := os.ReadFile(l.plist)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(secondPlist), "127.0.0.1:7879") {
		t.Fatalf("second install did not update plist")
	}

	// Failed third install rolls back to the previous working plist.
	l.args = []string{"node", "--dir", "/fake/state", "--listen", "127.0.0.1:7999", "--invite=false"}
	failBootstrap = true
	if err := l.install(); err == nil {
		t.Fatal("expected bootstrap failure")
	}
	afterRollback, err := os.ReadFile(l.plist)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterRollback) != string(secondPlist) {
		t.Fatalf("failed install did not roll back plist")
	}
}

func TestLaunchdGuardStopsCrashLoop(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), launchdStateFile)
	now := time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC)

	for i := 1; i <= launchdMaxFailures; i++ {
		g := &launchdGuard{
			path: statePath, version: "0.9.0", dir: "/fake/dir", listen: "127.0.0.1:7878",
			maxFailures: launchdMaxFailures, healthyWindow: launchdHealthyWindow,
			now: func() time.Time { return now },
		}
		stopBegin, _, err := g.begin()
		if stopBegin || err != nil {
			t.Fatalf("attempt %d begin: stop=%v err=%v", i, stopBegin, err)
		}
		now = now.Add(2 * time.Second)
		stop, st, err := g.finish(syscall.EADDRINUSE)
		if err != nil {
			t.Fatalf("attempt %d finish err: %v", i, err)
		}
		if st.LastFailureKind != failurePortConflict {
			t.Fatalf("attempt %d: kind = %q, want %q", i, st.LastFailureKind, failurePortConflict)
		}
		if i < launchdMaxFailures && stop {
			t.Fatalf("attempt %d stopped too early", i)
		}
		if i == launchdMaxFailures && (!stop || !st.StoppedForFailures) {
			t.Fatalf("attempt %d did not halt restart loop: stop=%v st=%+v", i, stop, st)
		}
	}

	// Clearing the state simulates reinstall; a run that becomes ready and
	// stays up past healthyWindow resets the counter to 0 on disk.
	_ = os.Remove(statePath)
	var healthyFire func()
	g := &launchdGuard{
		path: statePath, version: "0.9.0", dir: "/fake/dir", listen: "127.0.0.1:7878",
		maxFailures: launchdMaxFailures, healthyWindow: launchdHealthyWindow,
		now: func() time.Time { return now },
		afterFunc: func(_ time.Duration, fn func()) func() {
			healthyFire = fn
			return func() {}
		},
	}
	if stop, _, err := g.begin(); stop || err != nil {
		t.Fatalf("begin after reset: stop=%v err=%v", stop, err)
	}
	g.onReady()
	if healthyFire == nil {
		t.Fatal("onReady did not schedule healthy window timer")
	}
	healthyFire()
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("healthy timer did not clear state file: %v", err)
	}
	stop, st, err := g.finish(errors.New("transient failure"))
	if err != nil || stop || st.ConsecutiveFailures != 1 || st.StoppedForFailures {
		t.Fatalf("post-healthy crash did not start at 1: stop=%v st=%+v err=%v", stop, st, err)
	}

	// Clean shutdown clears the state file.
	stop, _, err = g.finish(nil)
	if err != nil || stop {
		t.Fatalf("clean shutdown: stop=%v err=%v", stop, err)
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean shutdown left state file: %v", err)
	}
}

func TestServiceConfigureNodeRejectsInvalidAgents(t *testing.T) {
	l := makeLaunchdTestService(t, "/fake/state")
	fl := flag.NewFlagSet("service install", flag.ContinueOnError)
	opts := nodeFlags(fl)
	if err := fl.Parse([]string{"--agents", "typo-agent"}); err != nil {
		t.Fatal(err)
	}
	if err := l.configureNode(opts); err == nil || !strings.Contains(err.Error(), "unknown agent") {
		t.Fatalf("configureNode accepted invalid --agents: %v", err)
	}
}

func TestLaunchdInstallRollbackReloadsPreviousService(t *testing.T) {
	l := makeLaunchdTestService(t, "/fake/state")
	installFakePlist(t, l)
	origPlist, err := os.ReadFile(l.plist)
	if err != nil {
		t.Fatal(err)
	}

	var calls []string
	failFirstBootstrap := true
	l.command = func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if args[0] == "bootstrap" && failFirstBootstrap {
			failFirstBootstrap = false
			return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit 5")
		}
		return nil, nil
	}
	l.args = []string{"node", "--dir", "/fake/state", "--listen", "127.0.0.1:7999", "--invite=false"}
	if err := l.install(); err == nil {
		t.Fatal("expected bootstrap failure")
	}
	gotPlist, err := os.ReadFile(l.plist)
	if err != nil || string(gotPlist) != string(origPlist) {
		t.Fatalf("plist was not restored on rollback")
	}
	bootstraps := 0
	for _, c := range calls {
		if strings.HasPrefix(c, "launchctl bootstrap ") {
			bootstraps++
		}
	}
	if bootstraps != 2 {
		t.Fatalf("expected rollback to reload previous service (2 bootstrap calls), got %d: %v", bootstraps, calls)
	}

	// If reloading the previous service also fails, error must say so.
	l.command = func(name string, args ...string) ([]byte, error) {
		if args[0] == "bootstrap" {
			return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit 5")
		}
		return nil, nil
	}
	err = l.install()
	if err == nil || !strings.Contains(err.Error(), "reload") {
		t.Fatalf("rollback reload failure not reported: %v", err)
	}
}

func TestLaunchdStatusPriorityPIDMismatchAndUnifiedStopped(t *testing.T) {
	shortBase, err := os.MkdirTemp("/tmp", "vs2")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortBase) })
	dataDir := filepath.Join(shortBase, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Run("dir occupied by app beats port conflict and crash loop", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = waiting\nruns = 3\nlast exit code = 1\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l.probePort = func(string) bool { return true }
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerApp, PID: 777, Version: "0.9.0", Dir: dir}, nil
		}
		if err := writeLaunchdRunState(filepath.Join(l.logs, launchdStateFile), launchdRunState{
			Dir: dataDir, Listen: "127.0.0.1:7878",
			ConsecutiveFailures: 3, LastFailureKind: failureDirBusy,
		}); err != nil {
			t.Fatal(err)
		}
		l.asJSON = true
		raw, err := l.status()
		if err != nil {
			t.Fatal(err)
		}
		var st launchdStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		if st.State != "stopped" || st.Runner != node.RunnerApp {
			t.Fatalf("occupied dir status = %+v, want state=stopped runner=app", st)
		}
	})

	t.Run("dir occupied by legacy node is recognized", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = not running\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l.probePort = func(string) bool { return true }
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: "unknown", Dir: dir}, node.ErrHealthUnsupported
		}
		l.asJSON = true
		raw, err := l.status()
		if err != nil {
			t.Fatal(err)
		}
		var st launchdStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		if st.State != "stopped" || !strings.Contains(st.Detail, "older Node") {
			t.Fatalf("legacy occupied dir status = %+v", st)
		}
	})

	t.Run("running PID mismatch is flagged", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = running\npid = 100\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerManual, PID: 200, Dir: dir}, nil
		}
		got, err := l.status()
		if err != nil || !strings.HasPrefix(got, "wrong directory:") {
			t.Fatalf("PID mismatch status = %q, %v; want wrong directory", got, err)
		}
	})

	t.Run("loaded not running is unified as stopped", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = not running\nlast exit code = 0\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l.asJSON = true
		raw, err := l.status()
		if err != nil {
			t.Fatal(err)
		}
		var st launchdStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		if st.State != "stopped" {
			t.Fatalf("loaded stopped state = %+v, want state=stopped", st)
		}
	})

	t.Run("signal exit code is parsed", func(t *testing.T) {
		info := parseLaunchdPrint([]byte("state = not running\nlast exit code = 6: Abort trap: 6\n"))
		if !info.hasExit || info.lastExit != 6 {
			t.Fatalf("parsed signal exit = %+v, want hasExit=true lastExit=6", info)
		}
	})
}

func TestLaunchdGuardSlowPreReadyFailureAndUnwritableState(t *testing.T) {
	// Slow startup failing after 75s BEFORE onReady must NOT reset failures to 1.
	statePath := filepath.Join(t.TempDir(), launchdStateFile)
	now := time.Date(2026, 12, 28, 2, 0, 0, 0, time.UTC)
	for i := 1; i <= launchdMaxFailures; i++ {
		cur := now
		g := &launchdGuard{
			path: statePath, version: "0.9.0", dir: "/fake/dir", listen: "127.0.0.1:7878",
			maxFailures: launchdMaxFailures, healthyWindow: launchdHealthyWindow,
			now: func() time.Time { return cur },
		}
		stopBegin, _, err := g.begin()
		if stopBegin || err != nil {
			t.Fatalf("slow attempt %d begin: stop=%v err=%v", i, stopBegin, err)
		}
		cur = cur.Add(75 * time.Second)
		stop, st, err := g.finish(errors.New("slow init timeout"))
		if err != nil {
			t.Fatalf("slow attempt %d finish err: %v", i, err)
		}
		if i == launchdMaxFailures && (!stop || !st.StoppedForFailures) {
			t.Fatalf("slow pre-ready failure %d did not stop restarts: stop=%v st=%+v", i, stop, st)
		}
		now = now.Add(80 * time.Second)
	}

	// Unrecovered crashes/panics/SIGKILL (where finish never runs) still count via begin.
	crashPath := filepath.Join(t.TempDir(), launchdStateFile)
	for i := 1; i <= launchdMaxFailures; i++ {
		g := newLaunchdGuard(crashPath, "0.9.0", "/fake/dir", "127.0.0.1:7878")
		stop, _, err := g.begin()
		if stop || err != nil {
			t.Fatalf("crash attempt %d begin stopped early: stop=%v err=%v", i, stop, err)
		}
	}
	gOver := newLaunchdGuard(crashPath, "0.9.0", "/fake/dir", "127.0.0.1:7878")
	stop, st, err := gOver.begin()
	if err != nil || !stop || !st.StoppedForFailures {
		t.Fatalf("begin after %d unrecovered crashes did not halt: stop=%v st=%+v err=%v", launchdMaxFailures, stop, st, err)
	}

	// Unwritable state path (occupied by a directory) must stop restarts with an error.
	dirAsFile := filepath.Join(t.TempDir(), launchdStateFile)
	if err := os.Mkdir(dirAsFile, 0o700); err != nil {
		t.Fatal(err)
	}
	gBad := newLaunchdGuard(dirAsFile, "0.9.0", "/fake/dir", "127.0.0.1:7878")
	stop, _, err = gBad.begin()
	if !stop || err == nil {
		t.Fatalf("unwritable state path did not stop restarts with reason: stop=%v err=%v", stop, err)
	}
}

func TestLaunchdInstallRollbackReloadsOnOperationNotPermitted(t *testing.T) {
	l := makeLaunchdTestService(t, "/fake/state")
	installFakePlist(t, l)
	origPlist, err := os.ReadFile(l.plist)
	if err != nil {
		t.Fatal(err)
	}

	var calls []string
	failFirstBootstrap := true
	l.command = func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		switch args[0] {
		case "bootstrap":
			if failFirstBootstrap {
				failFirstBootstrap = false
				return []byte("Bootstrap failed: 1: Operation not permitted"), errors.New("exit 1")
			}
			return nil, nil
		case "print-disabled":
			return []byte("disabled services = {\n\t\"vandra.node\" => enabled\n}\n"), nil
		default:
			return nil, nil
		}
	}
	l.args = []string{"node", "--dir", "/fake/state", "--listen", "127.0.0.1:7999", "--invite=false"}
	err = l.install()
	if err == nil {
		t.Fatal("expected bootstrap failure")
	}
	gotPlist, rErr := os.ReadFile(l.plist)
	if rErr != nil || string(gotPlist) != string(origPlist) {
		t.Fatal("previous plist not restored")
	}
	bootstraps := 0
	for _, c := range calls {
		if strings.HasPrefix(c, "launchctl bootstrap ") {
			bootstraps++
		}
	}
	if bootstraps != 2 {
		t.Fatalf("generic Operation not permitted skipped rollback reload; calls = %v", calls)
	}
}

func TestLaunchdStatusLegacyPlistPreMainCrashAndFreedPort(t *testing.T) {
	shortBase, err := os.MkdirTemp("/tmp", "vs3")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortBase) })
	dataDir := filepath.Join(shortBase, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Run("legacy plist without VANDRA_SERVICE reports running when PID and dir match", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		legacyPlist := strings.Replace(string(l.definition()),
			"\t\t<key>VANDRA_SERVICE</key>\n\t\t<string>launchd</string>\n", "", 1)
		if err := os.MkdirAll(filepath.Dir(l.plist), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(l.plist, []byte(legacyPlist), 0o644); err != nil {
			t.Fatal(err)
		}
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = running\npid = 500\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerManual, PID: 500, Version: "0.9.5", Dir: dir}, nil
		}
		l.asJSON = true
		raw, err := l.status()
		if err != nil {
			t.Fatal(err)
		}
		var st launchdStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		if st.State != "running" || st.PID != 500 {
			t.Fatalf("legacy plist status = %+v, want state=running pid=500", st)
		}
		if !strings.Contains(st.Detail, "service install") {
			t.Fatalf("legacy plist status should hint reinstall: %+v", st)
		}
	})

	t.Run("pre-main crash loop without state file uses launchd exit code and runs", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = waiting\nruns = 4\nlast exit code = 6: Abort trap: 6\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l.asJSON = true
		raw, err := l.status()
		if err != nil {
			t.Fatal(err)
		}
		var st launchdStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		if st.State != "crash loop" || st.Failures != 0 || !strings.Contains(st.Detail, "4 total runs") || !strings.Contains(st.Detail, "6: Abort trap: 6") {
			t.Fatalf("pre-main crash loop status = %+v, want state=crash loop with observed runs and exit code", st)
		}
	})

	t.Run("freed port reports state stopped with historical port conflict in detail", func(t *testing.T) {
		l := makeLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = not running\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		if err := writeLaunchdRunState(filepath.Join(l.logs, launchdStateFile), launchdRunState{
			Dir: dataDir, Listen: "127.0.0.1:7878",
			ConsecutiveFailures: 3, LastFailureKind: failurePortConflict,
			LastFailureError: "address already in use",
		}); err != nil {
			t.Fatal(err)
		}
		l.probePort = func(string) bool { return false }
		l.asJSON = true
		raw, err := l.status()
		if err != nil {
			t.Fatal(err)
		}
		var st launchdStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		if st.State != "stopped" || !strings.Contains(st.Detail, "port conflict") {
			t.Fatalf("freed port status = %+v, want state=stopped with historical detail", st)
		}
	})
}

func TestLaunchdGuardPanicThroughDeferPreservesCountAndStops(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), launchdStateFile)

	for i := 1; i <= launchdMaxFailures; i++ {
		g := newLaunchdGuard(statePath, "0.9.0", "/fake/dir", "127.0.0.1:7878")
		panicked := false
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			_ = runWithLaunchdGuard(g, func(string, error) {}, func() error {
				panic("sync init boom")
			})
		}()
		if !panicked {
			t.Fatalf("attempt %d did not propagate panic", i)
		}
		st, ok := readLaunchdRunState(statePath)
		if !ok || st.ConsecutiveFailures != i {
			t.Fatalf("attempt %d after panic: ok=%v st=%+v, want ConsecutiveFailures=%d", i, ok, st, i)
		}
	}

	// Next attempt after reaching limit halts before running fn.
	called := false
	stoppedMsg := ""
	gOver := newLaunchdGuard(statePath, "0.9.0", "/fake/dir", "127.0.0.1:7878")
	err := runWithLaunchdGuard(gOver, func(msg string, _ error) { stoppedMsg = msg }, func() error {
		called = true
		return nil
	})
	if err != nil || called || !strings.Contains(stoppedMsg, "5 consecutive failures") {
		t.Fatalf("post-panic-limit: err=%v called=%v msg=%q", err, called, stoppedMsg)
	}
	st, ok := readLaunchdRunState(statePath)
	if !ok || !st.StoppedForFailures {
		t.Fatalf("state not marked StoppedForFailures: ok=%v st=%+v", ok, st)
	}
}

func TestDetectLaunchdServiceLegacyPlist(t *testing.T) {
	dataDir := t.TempDir()
	l := makeLaunchdTestService(t, dataDir)
	legacyPlist := strings.Replace(string(l.definition()),
		"\t\t<key>VANDRA_SERVICE</key>\n\t\t<string>launchd</string>\n", "", 1)
	if err := os.MkdirAll(filepath.Dir(l.plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.plist, []byte(legacyPlist), 0o644); err != nil {
		t.Fatal(err)
	}

	args := []string{"--dir", dataDir, "--listen", "127.0.0.1:7878"}
	if !detectLaunchdService(args, env{"VANDRA_SERVICE": "launchd"}.get, "") {
		t.Fatal("explicit VANDRA_SERVICE=launchd not detected")
	}
	if !detectLaunchdService(args, env{"XPC_SERVICE_NAME": serviceLabel}.get, l.plist) {
		t.Fatal("legacy launchd plist with matching XPC_SERVICE_NAME and dir not detected")
	}
	if !detectLaunchdService(append([]string{"--network-name", "--stdin-tether"}, args...), env{"XPC_SERVICE_NAME": serviceLabel}.get, l.plist) {
		t.Fatal("value of --network-name was misread as --stdin-tether")
	}
	if detectLaunchdService(append(args, "--stdin-tether"), env{"XPC_SERVICE_NAME": serviceLabel}.get, l.plist) {
		t.Fatal("tethered app falsely detected as launchd service")
	}
	if detectLaunchdService(args, env{"XPC_SERVICE_NAME": "0"}.get, l.plist) {
		t.Fatal("manual terminal run falsely detected as launchd service")
	}
	if detectLaunchdService([]string{"--dir", t.TempDir()}, env{"XPC_SERVICE_NAME": serviceLabel}.get, l.plist) {
		t.Fatal("mismatched dir falsely detected as launchd service")
	}
}

func TestLaunchdPlistReadsFlagsNotTheirValues(t *testing.T) {
	raw := `<?xml version="1.0"?><plist version="1.0"><dict><key>Label</key><string>x</string><key>ProgramArguments</key><array>` +
		`<string>/bin/vandra</string><string>node</string><string>--dir</string><string>/data</string>` +
		`<string>--network-name</string><string>--dir=other</string><string>--lan</string><string>--listen=127.0.0.1:1</string></array></dict></plist>`
	got, err := parseLaunchdPlist([]byte(raw))
	if err != nil || got.Dir != "/data" || got.Listen != "127.0.0.1:1" {
		t.Fatalf("parseLaunchdPlist = %+v, %v", got, err)
	}
}

func TestServiceCommandsRefuseAnEmptyDirectory(t *testing.T) {
	for _, action := range []string{"start", "stop", "repair"} {
		if err := parseLaunchdActionFlags(&launchdService{}, action, []string{"--dir", ""}); err == nil {
			t.Errorf("%s took an empty directory", action)
		}
		if err := parseLaunchdActionFlags(&launchdService{}, action, nil); err != nil {
			t.Errorf("%s without a directory: %v", action, err)
		}
	}
}
