package main

import (
	"encoding/json"
	"errors"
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

	t.Run("port conflict from state and from live probe", func(t *testing.T) {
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
		got, err := l.status()
		if err != nil || !strings.HasPrefix(got, "port conflict:") {
			t.Fatalf("state port conflict: status = %q, %v", got, err)
		}

		// Without state file, port probe still detects conflict.
		_ = os.Remove(filepath.Join(l.logs, launchdStateFile))
		l.probePort = func(addr string) bool { return addr == "127.0.0.1:7878" }
		got, err = l.status()
		if err != nil || !strings.HasPrefix(got, "port conflict:") {
			t.Fatalf("probe port conflict: status = %q, %v", got, err)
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
			now: func() time.Time { return now }, startedAt: now,
		}
		now = now.Add(2 * time.Second)
		stop, st := g.finish(syscall.EADDRINUSE)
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

	// A long healthy run resets the streak to 1 instead of halting.
	g := &launchdGuard{
		path: statePath, version: "0.9.0", dir: "/fake/dir", listen: "127.0.0.1:7878",
		maxFailures: launchdMaxFailures, healthyWindow: launchdHealthyWindow,
		now: func() time.Time { return now.Add(2 * time.Minute) }, startedAt: now,
	}
	stop, st := g.finish(errors.New("transient failure"))
	if stop || st.ConsecutiveFailures != 1 || st.StoppedForFailures {
		t.Fatalf("healthy run did not reset streak: stop=%v st=%+v", stop, st)
	}

	// Clean shutdown clears the state file.
	stop, _ = g.finish(nil)
	if stop {
		t.Fatal("clean shutdown reported stopRestart")
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean shutdown left state file: %v", err)
	}
}
