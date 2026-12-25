//go:build !windows

package agentfind

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"golang.org/x/sys/unix"
)

// script writes an executable shell script at path.
func script(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// testFinder searches a fake home and the given search path, with no
// system directories and the given login shell.
func testFinder(t *testing.T, path []string, shell string) (*Finder, string) {
	home := tempDir(t)
	env := map[string]string{"PATH": strings.Join(path, string(os.PathListSeparator))}
	f := newFinder(system{}, home, func(k string) string { return env[k] })
	f.shell = shell
	// Leave the normal probe budget for macOS to assess newly written executables.
	f.loginTimeout = 300 * time.Millisecond
	return f, home
}

func TestAnNPMScriptNeedsItsNode(t *testing.T) {
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	prefix := filepath.Join(tmp, "npm")
	cli := filepath.Join(prefix, "lib", "node_modules", "fake-agent", "cli.js")
	if err := os.MkdirAll(filepath.Dir(cli), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cli, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../lib/node_modules/fake-agent/cli.js", filepath.Join(bin, "fake-agent")); err != nil {
		t.Fatal(err)
	}
	f, _ := testFinder(t, []string{bin}, "")
	q := Query{Agent: "fake", Names: []string{"fake-agent"}}

	obs := find(t, f, q)
	if len(obs) != 1 {
		t.Fatalf("found %d", len(obs))
	}
	inst := obs[0].Installation
	if inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_INCOMPLETE || inst.Version != "" {
		t.Fatalf("without node: %v", inst)
	}

	// The node npm installed beside it, which the probe runs it with
	// though the Node's own search path lacks it.
	script(t, filepath.Join(bin, "node"), `echo "1.4.2 (Fake Agent)"`)
	inst = find(t, f, q)[0].Installation
	if inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE ||
		inst.Runtime != filepath.Join(bin, "node") || inst.Method != apppb.InstallMethod_INSTALL_METHOD_NPM ||
		inst.Prefix != prefix || !inst.Writable || inst.Version != "1.4.2" ||
		inst.Found != apppb.AgentFound_AGENT_FOUND_SERVICE_PATH {
		t.Fatalf("with node: %v", inst)
	}
	if !strings.HasSuffix(inst.Target, filepath.Join("fake-agent", "cli.js")) {
		t.Fatalf("target %q", inst.Target)
	}
}

func TestAProgramThatCannotBeReadIsInaccessible(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	bin := t.TempDir()
	path := filepath.Join(bin, "fake-agent")
	script(t, path, "echo 1.0.0")
	if err := os.Chmod(path, 0o311); err != nil {
		t.Fatal(err)
	}
	f, _ := testFinder(t, []string{bin}, "")
	inst := find(t, f, Query{Names: []string{"fake-agent"}})[0].Installation
	if inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE || f.probeRuns != 0 {
		t.Fatalf("%v, %d probes", inst, f.probeRuns)
	}
}

// An executable FIFO named like an agent, or a link to one, is refused
// without being opened: opening it would wait for a writer forever.
func TestAFIFONamedLikeAnAgentDoesNotHangFinding(t *testing.T) {
	bin := t.TempDir()
	fifo := filepath.Join(bin, "fake-agent")
	if err := unix.Mkfifo(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fifo, filepath.Join(bin, "linked-agent")); err != nil {
		t.Fatal(err)
	}
	f, _ := testFinder(t, []string{bin}, "")
	done := make(chan []Observation, 1)
	go func() { done <- find(t, f, Query{Names: []string{"fake-agent", "linked-agent"}}) }()
	select {
	case obs := <-done:
		if len(obs) != 2 {
			t.Fatalf("found %d", len(obs))
		}
		for _, o := range obs {
			if o.Installation.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE || f.probeRuns != 0 {
				t.Fatalf("%v, %d probes", o.Installation, f.probeRuns)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("finding waited on the FIFO")
	}
}

func TestALoginShellThatHangsOrFloodsIsCutOffAndNotAskedAgain(t *testing.T) {
	for name, body := range map[string]string{
		"hangs":  `sleep 30 & sleep 30`,
		"floods": `while :; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; done`,
	} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			asked := filepath.Join(tmp, "asked")
			shell := filepath.Join(tmp, "shell")
			script(t, shell, "echo >> "+asked+"\n"+body)
			bin := filepath.Join(tmp, "bin")
			agent := filepath.Join(bin, "fake-agent")
			script(t, agent, "echo 2.0.0")
			// Exclude first-launch assessment from the login shell deadline.
			if err := exec.CommandContext(t.Context(), agent, "--version").Run(); err != nil {
				t.Fatal(err)
			}
			f, _ := testFinder(t, []string{bin}, shell)
			for range 2 {
				start := time.Now()
				obs := find(t, f, Query{Names: []string{"fake-agent"}})
				if len(obs) != 1 || obs[0].Installation.Version != "2.0.0" {
					t.Fatalf("found %v", obs)
				}
				if d := time.Since(start); d > 3*time.Second {
					t.Fatalf("took %v", d)
				}
			}
			// Under load it may be cut off before it says it was asked.
			if b, _ := os.ReadFile(asked); strings.Count(string(b), "\n") > 1 {
				t.Fatalf("asked %d times", strings.Count(string(b), "\n"))
			}
		})
	}
}

func TestALoginShellsPathIsSearched(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "login bin")
	script(t, filepath.Join(bin, "fake-agent"), "echo 3.0.0")
	shell := filepath.Join(tmp, "shell")
	// Startup files that print, would wait on a terminal if they had one,
	// and set a path never run as code and the proxy the user's terminal
	// takes; the script asked is run as a shell runs "-c".
	script(t, shell, `if (: </dev/tty) 2>/dev/null; then sleep 30; fi; read line; echo "welcome $(date)"; `+
		`PATH='`+bin+`:relative:$(touch `+tmp+`/ran):/usr/bin:/bin' https_proxy=http://127.0.0.1:7890 exec /bin/sh -c "$4"`)
	f, _ := testFinder(t, nil, shell)
	f.loginTimeout = LoginTimeout
	// Asked for a caller that gave up, it is asked again by the next.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if env := f.LoginEnv(cancelled); env != nil {
		t.Fatalf("login env for a caller that gave up: %v", env)
	}
	obs := find(t, f, Query{Names: []string{"fake-agent"}})
	if len(obs) != 1 || obs[0].Installation.Found != apppb.AgentFound_AGENT_FOUND_LOGIN_PATH {
		t.Fatalf("found %v", obs)
	}
	if _, err := os.Stat(filepath.Join(tmp, "ran")); err == nil {
		t.Fatal("the path was run")
	}
	if env := f.LoginEnv(context.Background()); len(env) != 1 || env["https_proxy"] != "http://127.0.0.1:7890" {
		t.Fatalf("login env %v", env)
	}
}

func TestFindingIsBounded(t *testing.T) {
	tmp := t.TempDir()
	var path []string
	for i := range MaxDirs + 8 {
		d := filepath.Join(tmp, "d", string(rune('a'+i/26))+string(rune('a'+i%26)))
		// Not executable, so that none is asked its version.
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "fake-agent"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		path = append(path, d)
	}
	last := filepath.Join(tmp, "last")
	script(t, filepath.Join(last, "only-last"), "echo 1.0.0")
	f, _ := testFinder(t, append(path, last), "")
	if obs := find(t, f, Query{Names: []string{"fake-agent"}}); len(obs) != MaxCandidates {
		t.Fatalf("%d candidates", len(obs))
	}
	if obs := find(t, f, Query{Names: []string{"only-last"}}); len(obs) != 0 {
		t.Fatalf("searched past %d directories: %v", MaxDirs, obs)
	}
}

func TestAVersionIsAskedOnlyWhenTheProgramChanges(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	path := filepath.Join(bin, "fake-agent")
	script(t, path, "echo 1.0.0")
	f, home := testFinder(t, []string{bin}, "")
	q := Query{Chosen: filepath.Join(home, "gone", "fake-agent"), Names: []string{"fake-agent"}}

	obs := find(t, f, q)
	if len(obs) != 2 || obs[0].Installation.Found != apppb.AgentFound_AGENT_FOUND_CHOSEN ||
		obs[0].Installation.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_MISSING {
		t.Fatalf("a chosen path that is gone: %v", obs)
	}
	find(t, f, q)
	if f.probeRuns != 1 || obs[1].Installation.Version != "1.0.0" {
		t.Fatalf("unchanged: %d probes, %q", f.probeRuns, obs[1].Installation.Version)
	}
	script(t, path, "echo 1.1.0 # upgraded")
	obs = find(t, f, q)
	if f.probeRuns != 2 || obs[1].Installation.Version != "1.1.0" {
		t.Fatalf("changed: %d probes, %q", f.probeRuns, obs[1].Installation.Version)
	}
}

func TestAGivenPathIsObservedAsChosen(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "somewhere", "fake-agent")
	script(t, path, "echo 0.7.1")
	f, _ := testFinder(t, nil, "")
	obs, err := f.Observe(context.Background(), Query{Chosen: path})
	if err != nil {
		t.Fatal(err)
	}
	if inst := obs.Installation; inst.Found != apppb.AgentFound_AGENT_FOUND_CHOSEN ||
		inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE || inst.Version != "0.7.1" {
		t.Fatalf("observed %v", inst)
	}
	for _, bad := range []string{"fake-agent", "relative/fake-agent", "/x\x00y", "/" + strings.Repeat("x", maxPath)} {
		if _, err := f.Observe(context.Background(), Query{Chosen: bad}); !errors.Is(err, ErrPath) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestOnlyAProgramAtANativePatternIsNative(t *testing.T) {
	f, home := testFinder(t, nil, "")
	version := filepath.Join(home, ".local", "share", "fake-agent", "versions", "1.2.0")
	script(t, version, "echo 1.2.0")
	link := filepath.Join(home, ".local", "bin", "fake-agent")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(version, link); err != nil {
		t.Fatal(err)
	}
	q := Query{Names: []string{"fake-agent"}}
	if inst := find(t, f, q)[0].Installation; inst.Method != apppb.InstallMethod_INSTALL_METHOD_UNSPECIFIED {
		t.Fatalf("native without a pattern: %v", inst)
	}
	q.Native = []string{"~/.local/share/fake-agent/versions/*"}
	inst := find(t, f, q)[0].Installation
	if inst.Method != apppb.InstallMethod_INSTALL_METHOD_NATIVE || inst.Prefix != filepath.Dir(version) {
		t.Fatalf("native: %v", inst)
	}
}

func TestAVoltaShimResolvesToWhatVoltaSays(t *testing.T) {
	f, home := testFinder(t, nil, "")
	bin := filepath.Join(home, ".volta", "bin")
	cli := filepath.Join(home, ".volta", "tools", "image", "packages", "fake-agent", "lib", "node_modules", "fake-agent", "cli.js")
	script(t, cli, "")
	if err := os.WriteFile(cli, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	asked := filepath.Join(home, "asked")
	script(t, filepath.Join(bin, "volta"), `[ "$1 $2" = "which fake-agent" ] || exit 1; echo >> `+asked+`; echo `+cli)
	script(t, filepath.Join(bin, "volta-shim"), "echo 5.0.0")
	if err := os.Symlink("volta-shim", filepath.Join(bin, "fake-agent")); err != nil {
		t.Fatal(err)
	}
	q := Query{Names: []string{"fake-agent"}}
	if inst := find(t, f, q)[0].Installation; inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_INCOMPLETE {
		t.Fatalf("without the node Volta pinned: %v", inst)
	}
	if err := os.Symlink("volta-shim", filepath.Join(bin, "node")); err != nil {
		t.Fatal(err)
	}
	inst := find(t, f, q)[0].Installation
	if inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE || inst.Target != cli ||
		inst.Runtime != filepath.Join(bin, "node") || inst.Method != apppb.InstallMethod_INSTALL_METHOD_VOLTA ||
		inst.Version != "5.0.0" {
		t.Fatalf("with node: %v", inst)
	}
	if b, _ := os.ReadFile(asked); strings.Count(string(b), "\n") != 1 {
		t.Fatalf("Volta asked %d times while unchanged", strings.Count(string(b), "\n"))
	}
}

func TestLocateOnlyDoesNotRunTheDiscoveredProgram(t *testing.T) {
	dir := tempDir(t)
	marker := filepath.Join(dir, "started")
	script(t, filepath.Join(dir, "agy"), "touch '"+marker+"'")
	f, _ := testFinder(t, []string{dir}, "")
	q := Query{Agent: "agy-acp", Names: []string{"agy"}, LocateOnly: true}
	obs := find(t, f, q)
	if len(obs) != 1 || obs[0].Installation.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
		t.Fatalf("not found: %v", obs)
	}
	q.Chosen = filepath.Join(dir, "agy")
	if _, err := f.Observe(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("ran discovered executable: %v", err)
	}
}

// A native installer may link its program from a directory on the search
// path to its own, in a home reached through a link: the program is still
// called native.
func TestANativeTargetUnderALinkedHomeIsNative(t *testing.T) {
	f, home := testFinder(t, nil, "")
	realHome := t.TempDir()
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHome, home); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(home, ".fake", "bin", "fake-agent")
	script(t, launcher, "echo 1.8.0")
	link := filepath.Join(home, ".local", "bin", "fake-agent")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(launcher, link); err != nil {
		t.Fatal(err)
	}
	inst := find(t, f, Query{Names: []string{"fake-agent"}, Dirs: []string{filepath.Dir(link)}, Native: []string{"~/.fake/bin/fake-agent"}})[0].Installation
	if inst.Method != apppb.InstallMethod_INSTALL_METHOD_NATIVE {
		t.Fatalf("method %v, target %s", inst.Method, inst.Target)
	}
}

// A native launcher that runs the release a file beside it names is
// asked its version again once that file changes, as by an update that
// leaves the launcher as it was.
func TestANativeLauncherIsAskedAgainWhenWhatItRunsChanges(t *testing.T) {
	f, home := testFinder(t, nil, "")
	current := filepath.Join(home, ".fake", "install", "current-version")
	launcher := filepath.Join(home, ".fake", "bin", "fake-agent")
	script(t, launcher, `cat "$(dirname "$0")/../install/current-version"`)
	write := func(v string, at time.Time) {
		if err := os.MkdirAll(filepath.Dir(current), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(current, []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(current, at, at); err != nil {
			t.Fatal(err)
		}
	}
	q := Query{Names: []string{"fake-agent"}, Dirs: []string{filepath.Dir(launcher)}, Native: []string{"~/.fake/bin/fake-agent"}, Selects: []string{"../install/current-version"}}
	now := time.Now()
	write("1.7.0", now)
	if v := find(t, f, q)[0].Installation.Version; v != "1.7.0" {
		t.Fatalf("version %q", v)
	}
	write("1.8.0", now.Add(time.Second))
	if v := find(t, f, q)[0].Installation.Version; v != "1.8.0" {
		t.Fatalf("after the update, version %q", v)
	}
}
