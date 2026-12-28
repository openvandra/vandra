//go:build !windows

package main

import (
	"bytes"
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

func makeManagedLaunchdTestService(t *testing.T, dataDir string) (*launchdService, string) {
	t.Helper()
	l := makeLaunchdTestService(t, dataDir)
	exePath := filepath.Join(t.TempDir(), "vandra")
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	l.exe = exePath
	l.args = []string{
		"node", "--dir", dataDir, "--listen", "127.0.0.1:7878",
		"--agents", "auto", "--invite=false", "--log", filepath.Join(l.logs, "node.log"),
	}
	l.checkExe = checkServiceExe
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	l.startWaitTimeout = 300 * time.Millisecond
	l.startPollInterval = 100 * time.Millisecond
	l.now = func() time.Time { return now }
	l.sleep = func(d time.Duration) { now = now.Add(d) }
	return l, exePath
}

func makeShortDataDir(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "vm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	dir := filepath.Join(base, "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLaunchdStartIdempotentConfirmationAndGuardrails(t *testing.T) {
	dataDir := makeShortDataDir(t)

	t.Run("not installed", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("Could not find service"), errors.New("exit 113")
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		l.asJSON = true
		out, err := l.start()
		if err == nil {
			t.Fatal("expected error for not installed service")
		}
		var res launchdActionResult
		if uErr := json.Unmarshal([]byte(out), &res); uErr != nil {
			t.Fatalf("json: %v: %s", uErr, out)
		}
		if res.Action != "start" || res.Result != "refused" || res.State != "not installed" {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("a definition gone after bootstrap does not count as started", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		bootstrapped := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				if !bootstrapped {
					return []byte("Could not find service"), errors.New("exit 113")
				}
				return []byte("state = running\npid = 4321\n"), nil
			case "bootstrap":
				bootstrapped = true
				return nil, os.Remove(l.plist)
			default:
				return []byte("disabled services = {\n}\n"), nil
			}
		}
		if out, err := l.start(); err == nil || !strings.Contains(err.Error(), "not confirmed") {
			t.Fatalf("start = %q, %v", out, err)
		}
	})

	t.Run("a job launchd starts by itself meanwhile is not a conflict", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		prints := 0
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				prints++
				if prints == 1 {
					return []byte("state = not running\n"), nil
				}
				return []byte("state = running\npid = 4321\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			default:
				t.Fatalf("start changed a job that was already running: %v", args)
				return nil, nil
			}
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 4321, Dir: dir}, nil
		}
		if out, err := l.start(); err != nil || !strings.Contains(out, "running, pid 4321") {
			t.Fatalf("start = %q, %v", out, err)
		}
	})

	t.Run("bootstrap waits until running and repeated start is idempotent", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		bootstrapped := false
		pollsAfterBootstrap := 0
		var calls []string
		l.command = func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch args[0] {
			case "print":
				if !bootstrapped {
					return []byte("Could not find service"), errors.New("exit 113")
				}
				pollsAfterBootstrap++
				if pollsAfterBootstrap < 2 {
					return []byte("state = waiting\n"), nil
				}
				return []byte("state = running\npid = 4321\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootstrap":
				bootstrapped = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			if pollsAfterBootstrap < 2 {
				return node.HealthInfo{}, errors.New("not running")
			}
			return node.HealthInfo{
				Status: "ok", Runner: node.RunnerService, Service: "launchd",
				PID: 4321, Version: "0.9.5", Dir: dir, Listen: "127.0.0.1:7878",
			}, nil
		}

		out, err := l.start()
		if err != nil {
			t.Fatalf("first start: %v", err)
		}
		if !strings.HasPrefix(out, "started: running, pid 4321") || pollsAfterBootstrap != 2 {
			t.Fatalf("first start output = %q, polls = %d", out, pollsAfterBootstrap)
		}

		// Second start is idempotent and does not invoke bootstrap or kickstart.
		calls = nil
		l.asJSON = true
		raw, err := l.start()
		if err != nil {
			t.Fatalf("second start: %v", err)
		}
		var res launchdActionResult
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			t.Fatal(err)
		}
		if res.Result != "already running" || res.State != "running" || res.PID != 4321 {
			t.Fatalf("second start json = %+v", res)
		}
		for _, c := range calls {
			if strings.Contains(c, "bootstrap") || strings.Contains(c, "kickstart") {
				t.Fatalf("repeated start unexpectedly ran %q", c)
			}
		}
	})

	t.Run("fails when service never confirms health after bootstrap, accepts older Node without health", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		bootstrapped := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				if bootstrapped {
					return []byte("state = running\npid = 4321\n"), nil
				}
				return []byte("Could not find service"), errors.New("exit 113")
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootstrap":
				bootstrapped = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		// Alive PID without health confirmation must fail rather than report started.
		out, err := l.start()
		if err == nil || !strings.Contains(err.Error(), "not confirmed") {
			t.Fatalf("unconfirmed health start: out=%q err=%v", out, err)
		}

		// Older Node returning ErrHealthUnsupported is accepted using existing status wording.
		bootstrapped = false
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			if !bootstrapped {
				return node.HealthInfo{}, errors.New("not running")
			}
			return node.HealthInfo{Status: "ok", Runner: "unknown", Dir: dir}, node.ErrHealthUnsupported
		}
		out, err = l.start()
		if err != nil || !strings.HasPrefix(out, "started: running, pid 4321") {
			t.Fatalf("legacy Node start: out=%q err=%v", out, err)
		}
	})

	t.Run("a job just launched is given time to confirm its health", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				return []byte("state = running\npid = 4321\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			default:
				t.Fatalf("start changed a job that was already running: %v", args)
				return nil, nil
			}
		}
		probes := 0
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			probes++
			if probes < 3 {
				return node.HealthInfo{}, errors.New("not running")
			}
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 4321, Dir: dir}, nil
		}
		if out, err := l.start(); err != nil || !strings.HasPrefix(out, "started: running, pid 4321") {
			t.Fatalf("start = %q, %v", out, err)
		}
	})

	t.Run("already running path refuses if re-inspection is not confirmed running", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		printCalls := 0
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				printCalls++
				if printCalls == 1 {
					return []byte("state = running\npid = 4321\n"), nil
				}
				return []byte("state = not running\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		out, err := l.start()
		if err == nil || strings.Contains(out, "already running") {
			t.Fatalf("flapping already-running start: out=%q err=%v", out, err)
		}
	})

	t.Run("kickstart when loaded but not running", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		running := false
		kickstarted := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				if running {
					return []byte("state = running\npid = 9001\n"), nil
				}
				return []byte("state = not running\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "kickstart":
				kickstarted = true
				running = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			if !running {
				return node.HealthInfo{}, errors.New("not running")
			}
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 9001, Dir: dir}, nil
		}
		out, err := l.start()
		if err != nil || !kickstarted || !strings.Contains(out, "started:") {
			t.Fatalf("kickstart start: out=%q err=%v kickstarted=%v", out, err, kickstarted)
		}
	})

	t.Run("refuses all crash-loop forms, corrupt state, wrong label, disabled, dir mismatch, missing exe, app owner, port conflict", func(t *testing.T) {
		// 1. ConsecutiveFailures >= 2 (same rule as status, even before StoppedForFailures)
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		kickstarted := false
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "kickstart" || args[0] == "bootstrap" {
				kickstarted = true
			}
			if args[0] == "print" {
				return []byte("state = waiting\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		statePath := filepath.Join(l.logs, launchdStateFile)
		if err := writeLaunchdRunState(statePath, launchdRunState{
			Dir: dataDir, ConsecutiveFailures: 2, LastFailureKind: failureCrashed,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := l.start(); err == nil || kickstarted || !strings.Contains(err.Error(), "service repair") {
			t.Fatalf("2-failure crash loop start: err=%v kickstarted=%v", err, kickstarted)
		}

		// 2. Corrupted state JSON refuses and hints repair
		if err := os.WriteFile(statePath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := l.start(); err == nil || kickstarted || !strings.Contains(err.Error(), "service repair") {
			t.Fatalf("corrupt state start: err=%v kickstarted=%v", err, kickstarted)
		}
		_ = os.Remove(statePath)

		// 3. Pre-main crash loop without state file (launchd runs >= 2 and non-zero exit)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "kickstart" || args[0] == "bootstrap" {
				kickstarted = true
			}
			if args[0] == "print" {
				return []byte("state = waiting\nruns = 3\nlast exit code = 6: Abort trap: 6\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		if _, err := l.start(); err == nil || kickstarted || !strings.Contains(err.Error(), "service repair") {
			t.Fatalf("pre-main crash loop start: err=%v kickstarted=%v", err, kickstarted)
		}

		// 4. Wrong Label in plist is refused
		wrongLabel := strings.Replace(string(l.definition()), "<string>"+serviceLabel+"</string>", "<string>com.example.other</string>", 1)
		if err := os.WriteFile(l.plist, []byte(wrongLabel), 0o644); err != nil {
			t.Fatal(err)
		}
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("Could not find service"), errors.New("exit 113")
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "label") {
			t.Fatalf("wrong label start err = %v", err)
		}
		installFakePlist(t, l)

		// 5. Disabled by macOS
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("Could not find service"), errors.New("exit 113")
			}
			return []byte("disabled services = {\n\t\"vandra.node\" => disabled\n}\n"), nil
		}
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "Login Items") {
			t.Fatalf("disabled start err = %v", err)
		}
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("Could not find service"), errors.New("exit 113")
			}
			return []byte("disabled services = {\n}\n"), nil
		}

		// 6. --dir mismatch
		l.expectedDir = filepath.Join(filepath.Dir(dataDir), "other")
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "expected") {
			t.Fatalf("dir mismatch start err = %v", err)
		}
		l.expectedDir = ""

		// 7. Missing executable
		l.checkExe = func(string) error { return errors.New("executable missing") }
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "service repair") {
			t.Fatalf("missing exe start err = %v", err)
		}
		l.checkExe = checkServiceExe

		// 8. Directory occupied by app
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerApp, PID: 777, Dir: dir}, nil
		}
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "app") {
			t.Fatalf("occupied start err = %v", err)
		}
		l.probeHealth = func(string) (node.HealthInfo, error) { return node.HealthInfo{}, errors.New("not running") }

		// 9. Port conflict
		l.probePort = func(string) bool { return true }
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "already in use") {
			t.Fatalf("port conflict start err = %v", err)
		}

		// 10. The job itself took the port after the health query
		launched := false
		l.probePort = func(string) bool { launched = true; return true }
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			if !launched {
				return node.HealthInfo{}, errors.New("not running")
			}
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 4321, Dir: dir}, nil
		}
		command := l.command
		l.command = func(name string, args ...string) ([]byte, error) {
			if launched && args[0] == "print" {
				return []byte("state = running\npid = 4321\n"), nil
			}
			return command(name, args...)
		}
		if out, err := l.start(); err != nil || !strings.Contains(out, "started") {
			t.Fatalf("start while launchd takes the port = %q, %v", out, err)
		}
	})
}

func TestLaunchdStopForceIdleUncertainAndIdempotent(t *testing.T) {
	dataDir := makeShortDataDir(t)

	setupRunning := func(t *testing.T) (*launchdService, *[]string, *bool) {
		t.Helper()
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		loaded := true
		var calls []string
		l.command = func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch args[0] {
			case "print":
				if loaded {
					return []byte("state = running\npid = 4321\n"), nil
				}
				return []byte("Could not find service"), errors.New("exit 113")
			case "bootout":
				loaded = false
				return nil, nil
			default:
				return nil, nil
			}
		}
		return l, &calls, &loaded
	}

	t.Run("refuses running service without --force", func(t *testing.T) {
		l, calls, loaded := setupRunning(t)
		l.asJSON = true
		raw, err := l.stop()
		if err == nil || !*loaded {
			t.Fatalf("stop did not refuse running service: err=%v loaded=%v", err, *loaded)
		}
		var res launchdActionResult
		if uErr := json.Unmarshal([]byte(raw), &res); uErr != nil {
			t.Fatalf("json: %v: %s", uErr, raw)
		}
		if res.Result != "refused" || res.State != "running" || res.PID != 4321 || !strings.Contains(res.Detail, "--force") {
			t.Fatalf("running refusal = %+v", res)
		}
		for _, c := range *calls {
			if strings.Contains(c, "bootout") || strings.Contains(c, "disable") {
				t.Fatalf("refused stop ran %q", c)
			}
		}
	})

	t.Run("stops running service with --force, keeps plist, never disables, and is repeatable", func(t *testing.T) {
		l, calls, loaded := setupRunning(t)
		origPlist, err := os.ReadFile(l.plist)
		if err != nil {
			t.Fatal(err)
		}
		l.force = true
		out, err := l.stop()
		if err != nil || *loaded {
			t.Fatalf("forced stop: out=%q err=%v loaded=%v", out, err, *loaded)
		}
		if !strings.HasPrefix(out, "stopped:") || !strings.Contains(out, "next login") {
			t.Fatalf("forced stop output = %q", out)
		}
		afterPlist, err := os.ReadFile(l.plist)
		if err != nil || string(afterPlist) != string(origPlist) {
			t.Fatalf("stop modified or removed plist: err=%v", err)
		}
		for _, c := range *calls {
			if strings.Contains(c, "disable") {
				t.Fatalf("stop must not disable future logins: %q", c)
			}
		}

		// Repeated stop when confirmed not loaded returns already stopped without bootout.
		*calls = nil
		l.force = false
		l.asJSON = true
		raw, err := l.stop()
		if err != nil {
			t.Fatalf("second stop: %v", err)
		}
		var res launchdActionResult
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			t.Fatal(err)
		}
		if res.Result != "already stopped" || res.State != "stopped" {
			t.Fatalf("second stop = %+v", res)
		}
		for _, c := range *calls {
			if strings.Contains(c, "bootout") {
				t.Fatalf("repeated stop unexpectedly ran %q", c)
			}
		}
	})

	t.Run("unloads directly without --force only for not running, refuses waiting without --force", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		bootedOut := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				return []byte("state = not running\nruns = 2\nlast exit code = 1\n"), nil
			case "bootout":
				bootedOut = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		out, err := l.stop()
		if err != nil || !bootedOut || !strings.HasPrefix(out, "stopped:") {
			t.Fatalf("not running stop: out=%q err=%v bootedOut=%v", out, err, bootedOut)
		}

		// waiting is not idle: refuses without --force, unloads with --force.
		bootedOut = false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				return []byte("state = waiting\nruns = 2\nlast exit code = 1\n"), nil
			case "bootout":
				bootedOut = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		if _, err := l.stop(); err == nil || bootedOut || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("waiting stop without force: err=%v bootedOut=%v", err, bootedOut)
		}
		l.force = true
		out, err = l.stop()
		if err != nil || !bootedOut || !strings.HasPrefix(out, "stopped:") {
			t.Fatalf("waiting stop with force: out=%q err=%v bootedOut=%v", out, err, bootedOut)
		}
	})

	t.Run("unforced stop re-checks before bootout and aborts if state changes", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		printCalls := 0
		bootedOut := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				printCalls++
				if printCalls == 1 {
					return []byte("state = not running\n"), nil
				}
				return []byte("state = running\npid = 8888\n"), nil
			case "bootout":
				bootedOut = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		if _, err := l.stop(); err == nil || bootedOut || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("recheck changed stop: err=%v bootedOut=%v", err, bootedOut)
		}
	})

	t.Run("launchctl print failure is never reported as already stopped and does not suggest --force", func(t *testing.T) {
		for _, force := range []bool{false, true} {
			l, _ := makeManagedLaunchdTestService(t, dataDir)
			installFakePlist(t, l)
			bootedOut := false
			l.force = force
			l.command = func(name string, args ...string) ([]byte, error) {
				if args[0] == "bootout" {
					bootedOut = true
				}
				return []byte("Operation not permitted"), errors.New("exit 1")
			}
			l.asJSON = true
			raw, err := l.stop()
			if err == nil || bootedOut {
				t.Fatalf("force=%v print error: err=%v bootedOut=%v raw=%s", force, err, bootedOut, raw)
			}
			if strings.Contains(err.Error(), "--force") {
				t.Fatalf("force=%v print error should not suggest --force: %v", force, err)
			}
			var res launchdActionResult
			if err := json.Unmarshal([]byte(raw), &res); err != nil {
				t.Fatal(err)
			}
			if res.Result == "already stopped" || res.Result == "stopped" {
				t.Fatalf("force=%v print error falsely reported stopped: %+v", force, res)
			}
		}
	})

	t.Run("unreadable launchctl print state refuses without --force and reports bootout error with --force", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("unexpected format without state line\n"), nil
			}
			return []byte("Boot-out failed: 3: No such process"), errors.New("exit 3")
		}
		if _, err := l.stop(); err == nil || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("unreadable stop without force: err=%v", err)
		}
		// With --force, a bootout failure (even not-loaded after unreadable print) reports error rather than already stopped.
		l.force = true
		if _, err := l.stop(); err == nil {
			t.Fatal("unreadable stop with --force and failing bootout must return error")
		}
	})

	t.Run("an unreadable definition blocks stop unless forced without --dir", func(t *testing.T) {
		for _, tc := range []struct {
			force, dir, stops bool
		}{{false, false, false}, {true, true, false}, {true, false, true}} {
			l, _, loaded := setupRunning(t)
			target := l.plist + ".target"
			if err := os.Rename(l.plist, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, l.plist); err != nil {
				t.Fatal(err)
			}
			l.force = tc.force
			if tc.dir {
				l.expectedDir = dataDir
			}
			_, err := l.stop()
			if (err == nil) != tc.stops || *loaded == tc.stops {
				t.Fatalf("%+v: err=%v loaded=%v", tc, err, *loaded)
			}
			if !tc.stops && !strings.Contains(err.Error(), "symlink") {
				t.Fatalf("%+v: err=%v", tc, err)
			}
		}
	})

	t.Run("refuses --dir mismatch", func(t *testing.T) {
		l, _, loaded := setupRunning(t)
		l.expectedDir = filepath.Join(filepath.Dir(dataDir), "other")
		if _, err := l.stop(); err == nil || !*loaded || !strings.Contains(err.Error(), "expected") {
			t.Fatalf("dir mismatch stop: err=%v loaded=%v", err, *loaded)
		}
	})
}

func TestLaunchdRepairStrictOwnershipPermissionsRollbackAndNoAutoStart(t *testing.T) {
	dataDir := makeShortDataDir(t)
	sentinel := filepath.Join(dataDir, "identity.json")
	if err := os.WriteFile(sentinel, []byte(`{"id":"keep"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("refuses running or waiting service and tells user to stop first", func(t *testing.T) {
		for _, stateLine := range []string{"state = running\npid = 4321\n", "state = waiting\n"} {
			l, newExe := makeManagedLaunchdTestService(t, dataDir)
			l.exe = "/old/vandra"
			installFakePlist(t, l)
			l.exe = newExe
			bootedOut := false
			l.command = func(name string, args ...string) ([]byte, error) {
				if args[0] == "bootout" || args[0] == "bootstrap" {
					bootedOut = true
				}
				return []byte(stateLine), nil
			}
			if _, err := l.repair(); err == nil || bootedOut || !strings.Contains(err.Error(), "vandra service stop") {
				t.Fatalf("repair (%q): err=%v bootedOut=%v", stateLine, err, bootedOut)
			}
			l.expectedDir = "/another user's/data"
			if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), `vandra service stop --force --dir '/another user'\''s/data'`) {
				t.Fatalf("repair (%q) with a directory: err=%v", stateLine, err)
			}
		}
	})

	t.Run("refuses broken, modified, legacy, custom KeepAlive, custom log, unsupported/duplicate/positional flags, foreign, and symlink plists without modifying them", func(t *testing.T) {
		baseSvc, _ := makeManagedLaunchdTestService(t, dataDir)
		validDef := string(baseSvc.definition())
		cut := strings.Index(validDef, "<key>KeepAlive</key>")

		cases := map[string]string{
			"plain text":       "not a plist at all\n",
			"truncated":        validDef[:cut],
			"legacy":           strings.Replace(validDef, "\t\t<key>VANDRA_SERVICE</key>\n\t\t<string>launchd</string>\n", "", 1),
			"foreign label":    strings.Replace(validDef, "<string>"+serviceLabel+"</string>", "<string>com.example.other</string>", 1),
			"custom env":       strings.Replace(validDef, "<key>VANDRA_SERVICE</key>", "<key>HTTP_PROXY</key>\n\t\t<string>http://127.0.0.1:8080</string>\n\t\t<key>VANDRA_SERVICE</key>", 1),
			"custom keep":      strings.Replace(validDef, "<key>SuccessfulExit</key>\n\t\t<false/>", "<key>PathState</key>\n\t\t<dict/>", 1),
			"extra key":        strings.Replace(validDef, "<key>RunAtLoad</key>", "<key>WorkingDirectory</key>\n\t<string>/tmp</string>\n\t<key>RunAtLoad</key>", 1),
			"custom log":       strings.Replace(validDef, filepath.Join(baseSvc.logs, "node.log"), sentinel, 1),
			"unsupported flag": strings.Replace(validDef, "\t</array>", "\t\t<string>--web</string>\n\t\t<string>/tmp/web</string>\n\t</array>", 1),
			"duplicate flag":   strings.Replace(validDef, "\t</array>", "\t\t<string>--log</string>\n\t\t<string>"+sentinel+"</string>\n\t</array>", 1),
			"positional arg":   strings.Replace(validDef, "\t</array>", "\t\t<string>extra-pos</string>\n\t</array>", 1),
		}
		for name, content := range cases {
			t.Run(name, func(t *testing.T) {
				l, _ := makeManagedLaunchdTestService(t, dataDir)
				if err := os.MkdirAll(filepath.Dir(l.plist), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(l.plist, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				l.command = func(name string, args ...string) ([]byte, error) {
					return []byte("Could not find service"), errors.New("exit 113")
				}
				if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), "uninstall") {
					t.Fatalf("%s: repair err = %v, want backup/uninstall/install refusal", name, err)
				}
				got, err := os.ReadFile(l.plist)
				if err != nil || string(got) != content {
					t.Fatalf("%s: repair modified file", name)
				}
			})
		}

		// Symlink plist must be refused.
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		if err := os.MkdirAll(filepath.Dir(l.plist), 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "elsewhere.plist")
		if err := os.WriteFile(target, l.definition(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, l.plist); err != nil {
			t.Fatal(err)
		}
		l.command = func(name string, args ...string) ([]byte, error) {
			return []byte("Could not find service"), errors.New("exit 113")
		}
		if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("symlink repair err = %v", err)
		}
	})

	t.Run("unloaded service: repairs moved exe and crash state, preserves mode 0600, does not auto-start, leaves Node data untouched", func(t *testing.T) {
		l, newExe := makeManagedLaunchdTestService(t, dataDir)
		l.args = []string{
			"node", "--dir", dataDir, "--listen", "127.0.0.1:7890",
			"--agents", "fake", "--invite=false", "--log", filepath.Join(l.logs, "node.log"), "--lan",
		}
		l.exe = "/old/moved/vandra"
		installFakePlist(t, l)
		if err := os.Chmod(l.plist, 0o600); err != nil {
			t.Fatal(err)
		}
		l.exe = newExe

		statePath := filepath.Join(l.logs, launchdStateFile)
		if err := writeLaunchdRunState(statePath, launchdRunState{
			Dir: dataDir, Listen: "127.0.0.1:7890",
			ConsecutiveFailures: 5, LastFailureKind: failureCrashed, StoppedForFailures: true,
		}); err != nil {
			t.Fatal(err)
		}

		var calls []string
		l.command = func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if args[0] == "print" {
				return []byte("Could not find service"), errors.New("exit 113")
			}
			return []byte("disabled services = {\n}\n"), nil
		}

		l.asJSON = true
		raw, err := l.repair()
		if err != nil {
			t.Fatalf("repair: %v", err)
		}
		var res launchdActionResult
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			t.Fatal(err)
		}
		if res.Result != "repaired" || res.State != "stopped" || !strings.Contains(res.Detail, "vandra service start") {
			t.Fatalf("unloaded repair result = %+v", res)
		}
		for _, c := range calls {
			if strings.Contains(c, "bootstrap") || strings.Contains(c, "bootout") {
				t.Fatalf("unloaded repair must not auto-start or reload: %q", c)
			}
		}
		fi, err := os.Stat(l.plist)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("repaired plist permissions = %v, want 0600", fi.Mode().Perm())
		}
		if _, err := os.Stat(filepath.Join(l.logs, "launchd.log")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("repair created unexpected launchd.log: %v", err)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("crash state not removed: %v", err)
		}
		repairedBytes, err := os.ReadFile(l.plist)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parseLaunchdPlist(repairedBytes)
		if err != nil || parsed.Args[0] != newExe || !strings.Contains(string(repairedBytes), "<string>--lan</string>") {
			t.Fatalf("repaired plist = %+v, err=%v", parsed, err)
		}
		gotSentinel, err := os.ReadFile(sentinel)
		if err != nil || string(gotSentinel) != `{"id":"keep"}` {
			t.Fatalf("repair touched Node data: %q, %v", gotSentinel, err)
		}

		// Second repair finds nothing to fix and returns unchanged.
		raw, err = l.repair()
		if err != nil {
			t.Fatalf("second repair: %v", err)
		}
		res = launchdActionResult{}
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			t.Fatal(err)
		}
		if res.Result != "unchanged" {
			t.Fatalf("second repair = %+v, want unchanged", res)
		}
	})

	t.Run("loaded idle service: reloads and rolls back plist, permissions, crash state, and loaded job on bootstrap failure", func(t *testing.T) {
		l, newExe := makeManagedLaunchdTestService(t, dataDir)
		l.exe = "/old/moved/vandra"
		installFakePlist(t, l)
		if err := os.Chmod(l.plist, 0o600); err != nil {
			t.Fatal(err)
		}
		origPlist, err := os.ReadFile(l.plist)
		if err != nil {
			t.Fatal(err)
		}
		l.exe = newExe

		statePath := filepath.Join(l.logs, launchdStateFile)
		if err := writeLaunchdRunState(statePath, launchdRunState{
			Dir: dataDir, ConsecutiveFailures: 5, StoppedForFailures: true,
		}); err != nil {
			t.Fatal(err)
		}
		origState, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}

		bootstraps := 0
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				return []byte("state = not running\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootout":
				return nil, nil
			case "bootstrap":
				bootstraps++
				if bootstraps == 1 {
					return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit 5")
				}
				return nil, nil
			default:
				return nil, nil
			}
		}

		if _, err := l.repair(); err == nil {
			t.Fatal("expected bootstrap failure")
		}
		gotPlist, err := os.ReadFile(l.plist)
		if err != nil || string(gotPlist) != string(origPlist) {
			t.Fatal("failed repair did not restore original plist")
		}
		if fi, err := os.Stat(l.plist); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("rollback changed plist permissions to %v", fi.Mode().Perm())
		}
		gotState, err := os.ReadFile(statePath)
		if err != nil || string(gotState) != string(origState) {
			t.Fatal("failed repair did not restore original crash state")
		}
		if bootstraps != 2 {
			t.Fatalf("rollback did not reload previous service: bootstraps=%d", bootstraps)
		}
	})

	t.Run("loaded repair re-checks state before bootout and rolls back if service starts running", func(t *testing.T) {
		l, newExe := makeManagedLaunchdTestService(t, dataDir)
		l.exe = "/old/moved/vandra"
		installFakePlist(t, l)
		origPlist, err := os.ReadFile(l.plist)
		if err != nil {
			t.Fatal(err)
		}
		l.exe = newExe

		statePath := filepath.Join(l.logs, launchdStateFile)
		if err := writeLaunchdRunState(statePath, launchdRunState{
			Dir: dataDir, ConsecutiveFailures: 5, StoppedForFailures: true,
		}); err != nil {
			t.Fatal(err)
		}
		origState, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}

		printCalls := 0
		bootedOut := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				printCalls++
				if printCalls == 1 {
					return []byte("state = not running\n"), nil
				}
				return []byte("state = running\npid = 9999\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootout":
				bootedOut = true
				return nil, nil
			default:
				return nil, nil
			}
		}

		if _, err := l.repair(); err == nil || bootedOut || !strings.Contains(err.Error(), "state changed") {
			t.Fatalf("recheck changed repair: err=%v bootedOut=%v", err, bootedOut)
		}
		gotPlist, err := os.ReadFile(l.plist)
		if err != nil || string(gotPlist) != string(origPlist) {
			t.Fatal("recheck abort did not roll back plist")
		}
		gotState, err := os.ReadFile(statePath)
		if err != nil || string(gotState) != string(origState) {
			t.Fatal("recheck abort did not roll back crash state")
		}
	})

	t.Run("rollback skips reload and preserves concurrently replaced plist", func(t *testing.T) {
		l, newExe := makeManagedLaunchdTestService(t, dataDir)
		l.exe = "/old/moved/vandra"
		installFakePlist(t, l)
		l.exe = newExe

		concurrentContent := []byte("concurrent custom plist\n")
		bootstraps := 0
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				return []byte("state = not running\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootout":
				// Simulate another process replacing the plist after repair wrote it.
				_ = writeFileAtomic(l.plist, concurrentContent, 0o644)
				return nil, nil
			case "bootstrap":
				bootstraps++
				return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit 5")
			default:
				return nil, nil
			}
		}

		_, err := l.repair()
		if err == nil || !strings.Contains(err.Error(), "modified concurrently") || !strings.Contains(err.Error(), "skipped reloading") {
			t.Fatalf("concurrent rollback err = %v", err)
		}
		got, rErr := os.ReadFile(l.plist)
		if rErr != nil || !bytes.Equal(got, concurrentContent) {
			t.Fatalf("rollback overwrote concurrently replaced plist: %q, %v", got, rErr)
		}
		if bootstraps != 1 {
			t.Fatalf("rollback should not reload when original plist was not restored: bootstraps=%d", bootstraps)
		}
	})

	t.Run("rejects FIFO without blocking on start, stop, repair, and status", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		if err := os.MkdirAll(filepath.Dir(l.plist), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(l.plist, 0o600); err != nil {
			t.Fatal(err)
		}
		l.command = func(name string, args ...string) ([]byte, error) {
			return []byte("Could not find service"), errors.New("exit 113")
		}
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO start err = %v", err)
		}
		if _, err := l.stop(); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO stop err = %v", err)
		}
		if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO repair err = %v", err)
		}
		if st, err := l.status(); err != nil || !strings.Contains(st, "not a regular file") {
			t.Fatalf("FIFO status = %q, %v", st, err)
		}
	})

	t.Run("refuses missing data directory without creating it", func(t *testing.T) {
		missingDir := filepath.Join(filepath.Dir(dataDir), "does-not-exist")
		l, _ := makeManagedLaunchdTestService(t, missingDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("Could not find service"), errors.New("exit 113")
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Fatalf("missing dir repair err = %v", err)
		}
		if _, err := os.Stat(missingDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("repair created missing Node data directory: %v", err)
		}
	})

	t.Run("does not reload a definition replaced during repair", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		replaced := []byte("<plist>someone else's</plist>")
		prints := 0
		var changed []string
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				prints++
				if prints == 2 {
					if err := os.WriteFile(l.plist, replaced, 0o644); err != nil {
						t.Fatal(err)
					}
				}
				return []byte("state = not running\nruns = 3\nlast exit code = 1\n"), nil
			case "bootout", "bootstrap":
				changed = append(changed, args[0])
				return nil, nil
			default:
				return []byte("disabled services = {\n}\n"), nil
			}
		}
		if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), "changed before repair could reload it") {
			t.Fatalf("repair err = %v", err)
		}
		if len(changed) != 0 {
			t.Fatalf("repair reloaded a replaced definition: %v", changed)
		}
		if got, err := os.ReadFile(l.plist); err != nil || !bytes.Equal(got, replaced) {
			t.Fatalf("repair changed the replaced definition: %q, %v", got, err)
		}
	})

	t.Run("does not bring back the crash count after another install", func(t *testing.T) {
		for _, stale := range []bool{false, true} {
			l, exe := makeManagedLaunchdTestService(t, dataDir)
			if stale {
				// Repair then rewrites the definition as well as the count.
				l.exe = "/old/moved/vandra"
			}
			installFakePlist(t, l)
			l.exe = exe
			original, err := os.ReadFile(l.plist)
			if err != nil {
				t.Fatal(err)
			}
			statePath := filepath.Join(l.logs, launchdStateFile)
			if err := os.WriteFile(statePath, []byte(`{"consecutive_failures":5}`), 0o600); err != nil {
				t.Fatal(err)
			}
			replaced := append(bytes.Clone(original), '\n')
			prints := 0
			l.command = func(name string, args ...string) ([]byte, error) {
				switch args[0] {
				case "print":
					prints++
					if prints == 2 {
						if err := writeFileAtomic(l.plist, replaced, 0o644); err != nil {
							t.Fatal(err)
						}
					}
					return []byte("state = not running\nruns = 3\nlast exit code = 1\n"), nil
				case "bootout", "bootstrap":
					t.Errorf("repair ran %s on a replaced definition", args[0])
					return nil, nil
				default:
					return []byte("disabled services = {\n}\n"), nil
				}
			}
			if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), "the plist was replaced") {
				t.Fatalf("repair err = %v", err)
			}
			if _, err := os.Lstat(statePath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("repair brought back the crash count: %v", err)
			}
			if got, err := os.ReadFile(l.plist); err != nil || !bytes.Equal(got, replaced) {
				t.Fatalf("repair changed the replaced definition: %q, %v", got, err)
			}
		}
	})

	t.Run("removes corrupt crash state file during repair", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		statePath := filepath.Join(l.logs, launchdStateFile)
		if err := os.WriteFile(statePath, []byte("{corrupt json"), 0o600); err != nil {
			t.Fatal(err)
		}
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("Could not find service"), errors.New("exit 113")
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		out, err := l.repair()
		if err != nil || !strings.Contains(out, "corrupted crash-loop state") {
			t.Fatalf("corrupt state repair: out=%q err=%v", out, err)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("corrupt state file remained: %v", err)
		}
	})
}

func TestServiceStartStopRepairNonMacOSAndFlags(t *testing.T) {
	// Linux systemd gives explicit hints for start/stop/repair while keeping status unchanged.
	sys, _ := testSystemdService(t, nil)
	for _, action := range []string{"start", "stop", "repair"} {
		var buf bytes.Buffer
		err := runServiceWith(sys.service, []string{action}, &buf)
		if err == nil || !strings.Contains(err.Error(), "not implemented on Linux") {
			t.Fatalf("systemd %s err = %v", action, err)
		}
	}

	// Windows Task Scheduler gives explicit hints for start/stop/repair.
	winSvc := &service{exe: `C:\vandra.exe`}
	win := &schtasksService{service: winSvc}
	winSvc.backend = win
	for _, action := range []string{"start", "stop", "repair"} {
		var buf bytes.Buffer
		err := runServiceWith(winSvc, []string{action}, &buf)
		if err == nil || !strings.Contains(err.Error(), "not implemented on Windows") {
			t.Fatalf("schtasks %s err = %v", action, err)
		}
	}

	// Launchd CLI flag parsing rejects unexpected positional arguments with exit 2.
	dataDir := makeShortDataDir(t)
	l, _ := makeManagedLaunchdTestService(t, dataDir)
	for _, args := range [][]string{
		{"start", "extra"},
		{"stop", "extra"},
		{"repair", "extra"},
		{"start", "--force"},
	} {
		var buf bytes.Buffer
		err := runServiceWith(l.service, args, &buf)
		var ee *exitError
		if !errors.As(err, &ee) || ee.status != 2 {
			t.Fatalf("runServiceWith(%v) = %v, want exit 2", args, err)
		}
	}
}
