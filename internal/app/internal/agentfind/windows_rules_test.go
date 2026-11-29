package agentfind

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// windowsFinder applies Windows' rules to a fake tree on any system, with
// env and the registry's Path values as given.
func windowsFinder(t *testing.T, env map[string]string, registry ...regPath) (*Finder, string) {
	home := tempDir(t)
	f := newFinder(system{windows: true, exts: parseExts("")}, home, func(k string) string { return env[k] })
	f.registry = func() []regPath { return registry }
	return f, home
}

func find(t *testing.T, f *Finder, q Query) []Observation {
	t.Helper()
	obs, err := f.Find(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return obs
}

// tempDir is a temporary directory past any links, as on macOS.
func tempDir(t *testing.T) string {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsRunsAnNPMShimAsItsScriptWithNode(t *testing.T) {
	prefix := filepath.Join(tempDir(t), "npm")
	write(t, filepath.Join(prefix, "fake-agent"), "#!/bin/sh\nexec node cli.js\n")
	write(t, filepath.Join(prefix, "fake-agent.ps1"), "& node cli.js\n")
	write(t, filepath.Join(prefix, "fake-agent.cmd"), "@ECHO off\r\nSETLOCAL\r\n"+
		`"%_prog%" "%dp0%\node_modules\fake-agent\cli.js" %*`+"\r\n")
	cli := filepath.Join(prefix, "node_modules", "fake-agent", "cli.js")
	write(t, cli, "#!/usr/bin/env node\n")
	f, _ := windowsFinder(t, map[string]string{"PATH": prefix})
	q := Query{Names: []string{"fake-agent"}}

	obs := find(t, f, q)
	if len(obs) != 1 {
		t.Fatalf("found %d", len(obs))
	}
	inst := obs[0].Installation
	if !strings.HasSuffix(inst.Path, "fake-agent.cmd") || inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_INCOMPLETE {
		t.Fatalf("without node: %v", inst)
	}

	write(t, filepath.Join(prefix, "node.exe"), "")
	inst = find(t, f, q)[0].Installation
	if inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE || inst.Target != cli ||
		inst.Runtime != filepath.Join(prefix, "node.exe") || inst.Method != apppb.InstallMethod_INSTALL_METHOD_NPM ||
		!strings.EqualFold(inst.Prefix, prefix) {
		t.Fatalf("with node: %v", inst)
	}

	// The sh script npm writes beside it is not a program Windows runs,
	// even when it is the one chosen.
	obs = find(t, f, Query{Chosen: filepath.Join(prefix, "fake-agent")})
	if obs[0].Installation.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE {
		t.Fatalf("chose the sh script: %v", obs[0].Installation)
	}
	write(t, filepath.Join(prefix, "other.cmd"), "@echo arbitrary batch program\r\n")
	obs = find(t, f, Query{Names: []string{"other"}})
	if obs[0].Installation.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE {
		t.Fatalf("a batch file that is no npm shim: %v", obs[0].Installation)
	}
}

func TestWindowsSearchesTheRegistryPathAndSkipsOtherSystems(t *testing.T) {
	root := tempDir(t)
	machine, user := filepath.Join(root, "machine"), filepath.Join(root, "user")
	write(t, filepath.Join(machine, "fake-agent.exe"), "")
	sep := string(filepath.Separator)
	f, _ := windowsFinder(t,
		map[string]string{"VROOT": root, "PATH": strings.ToUpper(machine) + string(os.PathListSeparator) + `\\wsl$\Ubuntu\usr\bin`},
		regPath{value: "%VROOT%" + sep + "machine;%UNSET%" + sep + "x", expand: true},
		regPath{value: `"` + user + `";` + filepath.Join(root, "fnm_multishells", "123_456")},
	)
	got := f.search(context.Background(), Query{}).paths()
	// The machine's directory once, though named in another case, and
	// neither WSL's nor a shell's fnm directory.
	want := []string{filepath.Clean(strings.ToUpper(machine)), user}
	if !slices.Equal(got[:min(len(got), 2)], want) || slices.ContainsFunc(got, func(d string) bool {
		return strings.Contains(d, "wsl$") || strings.Contains(d, "fnm_multishells") || strings.EqualFold(d, machine) && d != want[0]
	}) {
		t.Fatalf("searched %q, want %q first", got, want)
	}

	// A Node in WSL leaves Windows' drives to the Windows Node.
	wsl := newFinder(system{}, root, func(k string) string {
		return map[string]string{"WSL_DISTRO_NAME": "Ubuntu", "PATH": "/mnt/c/Users/x/AppData/Roaming/npm" + string(os.PathListSeparator) + user}[k]
	})
	if got := wsl.search(context.Background(), Query{}).paths(); got[0] != user || slices.ContainsFunc(got, func(d string) bool { return strings.HasPrefix(d, "/mnt/") }) {
		t.Fatalf("searched from WSL %q", got)
	}
}

func TestWindowsShimsAndAliasesResolve(t *testing.T) {
	root := tempDir(t)
	local := filepath.Join(root, "Local")
	f, home := windowsFinder(t, map[string]string{"LOCALAPPDATA": local})
	scoop := filepath.Join(home, "scoop")
	app := filepath.Join(scoop, "apps", "fake-agent", "current", "fake-agent.exe")
	write(t, filepath.Join(scoop, "shims", "fake-agent.exe"), "shim")
	write(t, filepath.Join(scoop, "shims", "fake-agent.shim"), `path = "`+app+`"`+"\r\n")

	obs := find(t, f, Query{Names: []string{"fake-agent"}})
	if len(obs) != 1 || obs[0].Installation.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_INCOMPLETE || obs[0].Installation.Target != app {
		t.Fatalf("scoop shim without its app: %v", obs)
	}
	write(t, app, "app")
	write(t, filepath.Join(local, "Microsoft", "WinGet", "Packages", "Vendor.Fake-Agent_Microsoft.Winget.Source_8wekyb3d8bbwe", "fake-agent.exe"), "pkg")
	write(t, filepath.Join(local, "Microsoft", "WindowsApps", "fake-agent.exe"), "")
	write(t, filepath.Join(home, ".local", "bin", "fake-agent.exe"), "copy")

	byDir := map[string]Observation{}
	// The vendor's installer copies its program into ~/.local/bin.
	for _, o := range find(t, f, Query{Names: []string{"fake-agent"}, Native: []string{`~\.local\bin\FAKE-AGENT.exe`, "~/.local/bin/fake-agent.exe"}}) {
		if o.Installation.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
			t.Fatalf("not available: %v", o.Installation)
		}
		byDir[filepath.Base(filepath.Dir(o.Installation.Path))] = o
	}
	if len(byDir) != 4 {
		t.Fatalf("found %v", byDir)
	}
	if byDir["shims"].Installation.Target != app {
		t.Fatalf("scoop: %v", byDir["shims"].Installation)
	}
	if alias := byDir["WindowsApps"]; !strings.Contains(alias.Fingerprint, " alias ") {
		t.Fatalf("alias stamped by size: %q", alias.Fingerprint)
	}
	if native := byDir["bin"].Installation; native.Method != apppb.InstallMethod_INSTALL_METHOD_NATIVE ||
		native.Prefix != filepath.Join(home, ".local", "bin") {
		t.Fatalf("native: %v", native)
	}
}
