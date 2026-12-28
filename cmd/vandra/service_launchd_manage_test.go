//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	l.probeActivity = func(string) (node.ActivityInfo, error) {
		return node.ActivityInfo{Known: true}, nil
	}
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

func TestLaunchdStartIdempotentAndGuardrails(t *testing.T) {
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

	t.Run("bootstrap when stopped and idempotent when already running", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		running := false
		var calls []string
		l.command = func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			switch args[0] {
			case "print":
				if running {
					return []byte("state = running\npid = 4321\n"), nil
				}
				return []byte("Could not find service"), errors.New("exit 113")
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootstrap":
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
			return node.HealthInfo{
				Status: "ok", Runner: node.RunnerService, Service: "launchd",
				PID: 4321, Version: "0.9.5", Dir: dir, Listen: "127.0.0.1:7878",
			}, nil
		}

		out, err := l.start()
		if err != nil {
			t.Fatalf("first start: %v", err)
		}
		if !strings.HasPrefix(out, "started: running, pid 4321") {
			t.Fatalf("first start output = %q", out)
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

	t.Run("refuses crash loop, disabled, dir mismatch, missing exe, app owner, and port conflict", func(t *testing.T) {
		// Crash loop halted
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return []byte("state = not running\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		if err := writeLaunchdRunState(filepath.Join(l.logs, launchdStateFile), launchdRunState{
			Dir: dataDir, ConsecutiveFailures: 5, StoppedForFailures: true, LastFailureKind: failureCrashed,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "service repair") {
			t.Fatalf("crash loop start err = %v, want hint to repair", err)
		}
		_ = os.Remove(filepath.Join(l.logs, launchdStateFile))

		// Disabled by macOS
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

		// --dir mismatch
		l.expectedDir = filepath.Join(filepath.Dir(dataDir), "other")
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "expected") {
			t.Fatalf("dir mismatch start err = %v", err)
		}
		l.expectedDir = ""

		// Missing executable
		l.checkExe = func(path string) error { return errors.New("executable missing") }
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "service repair") {
			t.Fatalf("missing exe start err = %v", err)
		}
		l.checkExe = checkServiceExe

		// Directory occupied by app
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerApp, PID: 777, Dir: dir}, nil
		}
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "app") {
			t.Fatalf("occupied start err = %v", err)
		}
		l.probeHealth = func(string) (node.HealthInfo, error) { return node.HealthInfo{}, errors.New("not running") }

		// Port conflict
		l.probePort = func(string) bool { return true }
		if _, err := l.start(); err == nil || !strings.Contains(err.Error(), "already in use") {
			t.Fatalf("port conflict start err = %v", err)
		}
	})
}

func TestLaunchdStopIdempotentTaskGuardsAndForce(t *testing.T) {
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
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 4321, Dir: dir}, nil
		}
		return l, &calls, &loaded
	}

	t.Run("refuses when tasks are running", func(t *testing.T) {
		l, calls, loaded := setupRunning(t)
		l.probeActivity = func(string) (node.ActivityInfo, error) {
			return node.ActivityInfo{Known: true, Turns: 2, Background: 1}, nil
		}
		l.asJSON = true
		raw, err := l.stop()
		if err == nil || !*loaded {
			t.Fatalf("stop did not refuse busy service: err=%v loaded=%v", err, *loaded)
		}
		var res launchdActionResult
		if uErr := json.Unmarshal([]byte(raw), &res); uErr != nil {
			t.Fatalf("json: %v: %s", uErr, raw)
		}
		if res.Result != "refused" || res.Activity == nil || res.Activity.Turns != 2 || !strings.Contains(res.Detail, "--force") {
			t.Fatalf("busy refusal = %+v", res)
		}
		for _, c := range *calls {
			if strings.Contains(c, "bootout") || strings.Contains(c, "disable") {
				t.Fatalf("refused stop ran %q", c)
			}
		}
	})

	t.Run("refuses when task status is uncertain or unavailable", func(t *testing.T) {
		cases := []struct {
			name  string
			probe func(string) (node.ActivityInfo, error)
		}{
			{
				name: "known false with zero counts",
				probe: func(string) (node.ActivityInfo, error) {
					return node.ActivityInfo{Known: false, UnknownReasons: []string{"background task status is not yet loaded"}}, nil
				},
			},
			{
				name: "older node unsupported",
				probe: func(string) (node.ActivityInfo, error) {
					return node.ActivityInfo{}, node.ErrActivityUnsupported
				},
			},
			{
				name: "socket unreachable",
				probe: func(string) (node.ActivityInfo, error) {
					return node.ActivityInfo{}, errors.New("connection refused")
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				l, calls, loaded := setupRunning(t)
				l.probeActivity = tc.probe
				if _, err := l.stop(); err == nil || !*loaded || !strings.Contains(err.Error(), "--force") {
					t.Fatalf("uncertain stop: err=%v loaded=%v", err, *loaded)
				}
				for _, c := range *calls {
					if strings.Contains(c, "bootout") {
						t.Fatalf("uncertain stop ran %q", c)
					}
				}
			})
		}
	})

	t.Run("stops cleanly when idle, keeps plist intact, never disables, and is repeatable", func(t *testing.T) {
		l, calls, _ := setupRunning(t)
		origPlist, err := os.ReadFile(l.plist)
		if err != nil {
			t.Fatal(err)
		}
		out, err := l.stop()
		if err != nil {
			t.Fatalf("idle stop: %v", err)
		}
		if !strings.HasPrefix(out, "stopped:") || !strings.Contains(out, "next login") {
			t.Fatalf("idle stop output = %q", out)
		}
		// Plist must remain untouched so the service starts at next login.
		afterPlist, err := os.ReadFile(l.plist)
		if err != nil || string(afterPlist) != string(origPlist) {
			t.Fatalf("stop modified or removed plist: err=%v", err)
		}
		for _, c := range *calls {
			if strings.Contains(c, "disable") {
				t.Fatalf("stop must not disable future logins: %q", c)
			}
		}

		// Repeated stop is idempotent and succeeds without running bootout again.
		*calls = nil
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

	t.Run("force overrides busy and uncertain task status", func(t *testing.T) {
		l, _, loaded := setupRunning(t)
		l.probeActivity = func(string) (node.ActivityInfo, error) {
			return node.ActivityInfo{}, errors.New("timed out")
		}
		l.force = true
		out, err := l.stop()
		if err != nil || *loaded || !strings.Contains(out, "--force") {
			t.Fatalf("forced stop: out=%q err=%v loaded=%v", out, err, *loaded)
		}
	})

	t.Run("refuses --dir mismatch", func(t *testing.T) {
		l, _, loaded := setupRunning(t)
		l.expectedDir = filepath.Join(filepath.Dir(dataDir), "other")
		if _, err := l.stop(); err == nil || !*loaded || !strings.Contains(err.Error(), "expected") {
			t.Fatalf("dir mismatch stop: err=%v loaded=%v", err, *loaded)
		}
	})

	t.Run("refuses PID mismatch as uncertain", func(t *testing.T) {
		l, _, loaded := setupRunning(t)
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			return node.HealthInfo{Status: "ok", Runner: node.RunnerManual, PID: 9999, Dir: dir}, nil
		}
		if _, err := l.stop(); err == nil || !*loaded || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("PID mismatch stop: err=%v loaded=%v", err, *loaded)
		}
	})

	t.Run("unloads loaded waiting job cleanly", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		bootedOut := false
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
		out, err := l.stop()
		if err != nil || !bootedOut || !strings.HasPrefix(out, "stopped:") {
			t.Fatalf("waiting stop: out=%q err=%v bootedOut=%v", out, err, bootedOut)
		}
	})
}

func TestLaunchdRepairOwnFilesRollbackAndForeignRefusal(t *testing.T) {
	dataDir := makeShortDataDir(t)
	sentinel := filepath.Join(dataDir, "identity.json")
	if err := os.WriteFile(sentinel, []byte(`{"id":"keep"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("refuses unrecognized plists and symlinks without modifying them", func(t *testing.T) {
		cases := map[string]string{
			"plain text":    "not a plist at all\n",
			"foreign label": `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Label</key><string>com.example.other</string><key>ProgramArguments</key><array><string>/usr/bin/true</string></array></dict></plist>`,
			"custom script": `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Label</key><string>vandra.node</string><key>ProgramArguments</key><array><string>/usr/local/bin/my-wrapper.sh</string><string>node</string></array></dict></plist>`,
			"unknown key":   `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Label</key><string>vandra.node</string><key>WorkingDirectory</key><string>/tmp</string><key>ProgramArguments</key><array><string>/opt/vandra</string><string>node</string></array><key>EnvironmentVariables</key><dict><key>VANDRA_SERVICE</key><string>launchd</string></dict></dict></plist>`,
			"custom env":    `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Label</key><string>vandra.node</string><key>ProgramArguments</key><array><string>/opt/vandra</string><string>node</string><string>--dir</string><string>/tmp/d</string></array><key>EnvironmentVariables</key><dict><key>VANDRA_SERVICE</key><string>launchd</string><key>HTTP_PROXY</key><string>http://127.0.0.1:8080</string></dict></dict></plist>`,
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
				if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), "unrecognized") {
					t.Fatalf("%s: repair err = %v, want unrecognized refusal", name, err)
				}
				got, err := os.ReadFile(l.plist)
				if err != nil || string(got) != content {
					t.Fatalf("%s: repair modified unrecognized file", name)
				}
			})
		}

		// Symlink plist must also be refused.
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
		if _, err := l.repair(); err == nil || !strings.Contains(err.Error(), "non-regular") {
			t.Fatalf("symlink repair err = %v, want non-regular refusal", err)
		}
	})

	t.Run("repairs moved binary path and crash loop while preserving flags and Node data", func(t *testing.T) {
		l, newExe := makeManagedLaunchdTestService(t, dataDir)
		l.args = []string{
			"node", "--dir", dataDir, "--listen", "127.0.0.1:7890",
			"--agents", "fake", "--invite=false", "--log", filepath.Join(l.logs, "node.log"), "--lan",
		}
		l.exe = "/old/moved/vandra"
		installFakePlist(t, l)
		l.exe = newExe

		statePath := filepath.Join(l.logs, launchdStateFile)
		if err := writeLaunchdRunState(statePath, launchdRunState{
			Dir: dataDir, Listen: "127.0.0.1:7890",
			ConsecutiveFailures: 5, LastFailureKind: failureCrashed, StoppedForFailures: true,
		}); err != nil {
			t.Fatal(err)
		}

		bootstrapped := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				if bootstrapped {
					return []byte("state = running\npid = 5555\n"), nil
				}
				return []byte("state = not running\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootout":
				return nil, nil
			case "bootstrap":
				bootstrapped = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			if !bootstrapped {
				return node.HealthInfo{}, errors.New("not running")
			}
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 5555, Version: "0.9.5", Dir: dir, Listen: "127.0.0.1:7890"}, nil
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
		if res.Result != "repaired" || res.State != "running" || res.PID != 5555 || len(res.Changes) < 2 {
			t.Fatalf("repair result = %+v", res)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("crash state not removed: %v", err)
		}
		repairedBytes, err := os.ReadFile(l.plist)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parseLaunchdPlist(repairedBytes)
		if err != nil {
			t.Fatalf("repaired plist invalid: %v", err)
		}
		if parsed.Args[0] != newExe || parsed.Listen != "127.0.0.1:7890" || !parsed.HasServiceMarker {
			t.Fatalf("repaired plist = %+v", parsed)
		}
		if !strings.Contains(string(repairedBytes), "<string>--lan</string>") {
			t.Fatalf("repair dropped --lan flag:\n%s", repairedBytes)
		}
		// Node data must remain completely untouched.
		gotSentinel, err := os.ReadFile(sentinel)
		if err != nil || string(gotSentinel) != `{"id":"keep"}` {
			t.Fatalf("repair touched Node data: %q, %v", gotSentinel, err)
		}

		// Running repair again on a healthy service is a no-op (does not restart).
		restarted := false
		l.command = func(name string, args ...string) ([]byte, error) {
			if args[0] == "bootout" || args[0] == "bootstrap" {
				restarted = true
			}
			if args[0] == "print" {
				return []byte("state = running\npid = 5555\n"), nil
			}
			return []byte("disabled services = {\n}\n"), nil
		}
		raw, err = l.repair()
		if err != nil {
			t.Fatalf("second repair: %v", err)
		}
		res = launchdActionResult{}
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			t.Fatal(err)
		}
		if res.Result != "unchanged" || restarted {
			t.Fatalf("second repair = %+v, restarted=%v", res, restarted)
		}
	})

	t.Run("repairs truncated Vandra plist", func(t *testing.T) {
		l, newExe := makeManagedLaunchdTestService(t, dataDir)
		full := string(l.definition())
		cut := strings.Index(full, "<key>KeepAlive</key>")
		if cut <= 0 {
			t.Fatal("unexpected plist layout")
		}
		if err := os.MkdirAll(filepath.Dir(l.plist), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(l.plist, []byte(full[:cut]), 0o644); err != nil {
			t.Fatal(err)
		}
		bootstrapped := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				if bootstrapped {
					return []byte("state = running\npid = 6001\n"), nil
				}
				return []byte("Could not find service"), errors.New("exit 113")
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootout":
				return []byte("Boot-out failed: 3: No such process"), errors.New("exit 3")
			case "bootstrap":
				bootstrapped = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			if !bootstrapped {
				return node.HealthInfo{}, errors.New("not running")
			}
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 6001, Dir: dir}, nil
		}
		out, err := l.repair()
		if err != nil || !strings.Contains(out, "rebuilt corrupted service definition") {
			t.Fatalf("truncated repair: out=%q err=%v", out, err)
		}
		repaired, err := os.ReadFile(l.plist)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parseLaunchdPlist(repaired)
		if err != nil || parsed.Args[0] != newExe || !sameResolvedPath(parsed.Dir, dataDir) {
			t.Fatalf("rebuilt plist = %+v, err=%v", parsed, err)
		}
	})

	t.Run("rolls back plist, crash state, and loaded job when bootstrap fails", func(t *testing.T) {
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
		gotState, err := os.ReadFile(statePath)
		if err != nil || string(gotState) != string(origState) {
			t.Fatal("failed repair did not restore original crash state")
		}
		if bootstraps != 2 {
			t.Fatalf("rollback did not reload previous service: bootstraps=%d", bootstraps)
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

	t.Run("removes corrupt crash state file during repair", func(t *testing.T) {
		l, _ := makeManagedLaunchdTestService(t, dataDir)
		installFakePlist(t, l)
		statePath := filepath.Join(l.logs, launchdStateFile)
		if err := os.WriteFile(statePath, []byte("{corrupt json"), 0o600); err != nil {
			t.Fatal(err)
		}
		bootstrapped := false
		l.command = func(name string, args ...string) ([]byte, error) {
			switch args[0] {
			case "print":
				if bootstrapped {
					return []byte("state = running\npid = 7001\n"), nil
				}
				return []byte("state = not running\n"), nil
			case "print-disabled":
				return []byte("disabled services = {\n}\n"), nil
			case "bootout":
				return nil, nil
			case "bootstrap":
				bootstrapped = true
				return nil, nil
			default:
				return nil, nil
			}
		}
		l.probeHealth = func(dir string) (node.HealthInfo, error) {
			if !bootstrapped {
				return node.HealthInfo{}, errors.New("not running")
			}
			return node.HealthInfo{Status: "ok", Runner: node.RunnerService, PID: 7001, Dir: dir}, nil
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
