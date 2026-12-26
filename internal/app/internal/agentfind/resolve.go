package agentfind

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

// installationID is stable while path is.
func (s system) installationID(path string) string {
	sum := sha256.Sum256([]byte(s.key(path)))
	return hex.EncodeToString(sum[:8])
}

// resolved is a program as found: what is published of it and how it is
// run, which on Windows is not always its path.
type resolved struct {
	inst        *apppb.AgentInstallation
	fingerprint string // empty for one not available
	// script is the file the runtime runs, for an npm shim on Windows;
	// program is what a shim runs directly in its place.
	script, program string
}

// resolve says what the program at path is: what it resolves to past
// links and shims, what it needs to run, how it was installed and whether
// it can be updated in place. search is where its runtime is looked for
// after its own directory; native and selects are Query.Native and
// Query.Selects.
func (f *Finder) resolve(ctx context.Context, path string, found apppb.AgentFound, search, native, selects []string) resolved {
	inst := &apppb.AgentInstallation{Id: f.installationID(path), Path: path, Found: found}
	r := resolved{inst: inst}
	st := f.stamp(path)
	inst.Target, inst.Availability, inst.Problem = st.Target, st.Availability, st.Problem
	if st.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
		return r
	}
	incomplete := func(problem string) resolved {
		inst.Availability, inst.Problem = apppb.AgentAvailability_AGENT_AVAILABILITY_INCOMPLETE, problem
		r.fingerprint = ""
		return r
	}
	r.fingerprint = st.Fingerprint
	if f.voltaShim(path) {
		return f.resolveVolta(ctx, r, search, native)
	}
	runtimeName := ""
	switch {
	case f.appAlias(path):
		// Run as it is; Windows says what it runs.
	case f.windows && (f.ext(st.Target) == ".cmd" || f.ext(st.Target) == ".bat"):
		rel, direct, ok := shimTarget(st.Target)
		if !ok {
			inst.Availability, inst.Problem = apppb.AgentAvailability_AGENT_AVAILABILITY_INACCESSIBLE, "it is a batch file, which Vandra does not run"
			return r
		}
		target := filepath.Join(filepath.Dir(st.Target), filepath.FromSlash(rel))
		ts := f.stampFile(target)
		inst.Target = ts.Target
		if ts.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
			return incomplete("what it runs is not there")
		}
		r.fingerprint = ts.Fingerprint
		if direct {
			r.program = ts.Target
		} else {
			r.script, runtimeName = ts.Target, "node.exe"
		}
	case f.windows && f.ext(st.Target) == ".exe":
		if target, ok := scoopTarget(st.Target); ok {
			ts := f.stampFile(target)
			inst.Target = ts.Target
			if ts.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
				return incomplete("what it runs is not there")
			}
			r.fingerprint = ts.Fingerprint
		}
	case !f.windows:
		runtimeName = interpreter(st.Target)
	}
	if runtimeName != "" {
		rt, ok := f.findRuntime(runtimeName, filepath.Dir(path), search)
		inst.Runtime = rt
		if !ok {
			name := strings.TrimSuffix(filepath.Base(runtimeName), ".exe")
			return incomplete("it needs " + name + ", which is not there")
		}
	}
	f.method(inst, native)
	if inst.Method == apppb.InstallMethod_INSTALL_METHOD_NATIVE {
		r.fingerprint += selected(inst.Target, selects)
	}
	return r
}

// selected stamps the files selects name beside target, for its
// fingerprint: each by its size and time, or as missing.
func selected(target string, selects []string) string {
	var b strings.Builder
	for _, rel := range selects {
		p := filepath.Join(filepath.Dir(target), filepath.FromSlash(rel))
		if info, err := os.Stat(p); err == nil {
			fmt.Fprintf(&b, " %s %d %d", p, info.Size(), info.ModTime().UnixNano())
		} else {
			b.WriteString(" " + p + " -")
		}
	}
	return b.String()
}

// stampFile stamps a file a shim runs, which need not have the extension
// Windows runs a program by.
func (f *Finder) stampFile(path string) Stamp {
	return system{exts: []string{strings.ToLower(filepath.Ext(path))}, windows: f.windows}.stamp(path)
}

// shimTarget is what an npm shim on Windows runs, relative to its folder,
// as agentprocess.Command reads it: a script for node, or with native, a
// program run as it is.
func shimTarget(shim string) (string, bool, bool) {
	b, err := readHead(shim, 64<<10)
	if err != nil {
		return "", false, false
	}
	return agentprocess.NPMTarget(string(b))
}

// scoopTarget is the program a Scoop shim runs, as the ".shim" file
// beside it says in its "path = …" line.
func scoopTarget(exe string) (string, bool) {
	b, err := readHead(strings.TrimSuffix(exe, filepath.Ext(exe))+".shim", 16<<10)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "path" {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"`)
		return v, v != ""
	}
	return "", false
}

func readHead(path string, limit int64) ([]byte, error) {
	file, _, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return io.ReadAll(io.LimitReader(file, limit))
}

// interpreter is what a script's "#!" line runs it with: an absolute
// path, or a name env looks up; empty for a program that is no script.
func interpreter(path string) string {
	head, err := readHead(path, 256)
	if err != nil || !bytes.HasPrefix(head, []byte("#!")) {
		return ""
	}
	line, _, _ := bytes.Cut(head[2:], []byte("\n"))
	fields := strings.Fields(string(line))
	if len(fields) == 0 {
		return ""
	}
	if filepath.Base(fields[0]) != "env" {
		return fields[0]
	}
	for _, f := range fields[1:] {
		if strings.HasPrefix(f, "-") || strings.Contains(f, "=") {
			continue
		}
		return f
	}
	return ""
}

// findRuntime finds an interpreter: an absolute one where it says, a
// name beside the program first, as npm puts node, and then on search.
func (f *Finder) findRuntime(name, beside string, search []string) (string, bool) {
	if filepath.IsAbs(name) {
		return name, f.stamp(name).Availability == apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE
	}
	if strings.ContainsAny(name, `/\`) {
		return "", false
	}
	path, st := f.lookIn(append([]string{beside}, search...), name)
	if st.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
		return "", false
	}
	return path, true
}

// method says how inst was installed, where that method keeps it, and
// whether the Node's user may change it there.
func (f *Finder) method(inst *apppb.AgentInstallation, native []string) {
	target, bin := inst.Target, filepath.Dir(inst.Path)
	sep := string(filepath.Separator)
	before := func(marker string) (string, bool) {
		i := strings.Index(f.fold(target), f.fold(sep+marker+sep))
		if i < 0 {
			return "", false
		}
		return target[:i], true
	}
	var need []string
	switch {
	case f.under(target, join(f.bunHome(), "install", "global")):
		inst.Method, inst.Prefix = apppb.InstallMethod_INSTALL_METHOD_BUN, f.bunHome()
		need = []string{join(inst.Prefix, "install", "global"), bin}
	case brewRoom(before) != "":
		room := brewRoom(before)
		inst.Method = apppb.InstallMethod_INSTALL_METHOD_HOMEBREW
		inst.Prefix, _ = before(room)
		need = []string{filepath.Join(inst.Prefix, room), bin}
	default:
		modules := filepath.Join("lib", "node_modules")
		if f.windows {
			modules = "node_modules"
		}
		if prefix, ok := before(modules); ok {
			inst.Method, inst.Prefix = apppb.InstallMethod_INSTALL_METHOD_NPM, prefix
			need = []string{filepath.Join(prefix, modules), bin}
			break
		}
		if prefix := f.nativePrefix(inst, native); prefix != "" {
			inst.Method, inst.Prefix = apppb.InstallMethod_INSTALL_METHOD_NATIVE, prefix
			need = []string{prefix, bin}
			break
		}
		need = []string{filepath.Dir(target), bin}
	}
	inst.Writable = true
	for _, d := range need {
		if !writable(d) {
			inst.Writable = false
		}
	}
}

// nativePrefix is the directory of the native pattern inst's path or
// target matches, where the vendor's installer keeps it; empty if none.
func (f *Finder) nativePrefix(inst *apppb.AgentInstallation, native []string) string {
	for _, pattern := range native {
		if strings.HasPrefix(pattern, "~/") || strings.HasPrefix(pattern, `~\`) {
			if f.home == "" {
				continue
			}
			pattern = filepath.Join(f.home, pattern[2:])
		}
		pattern = filepath.Clean(pattern)
		for _, pat := range resolvedPatterns(pattern) {
			for _, p := range []string{inst.Path, inst.Target} {
				if ok, err := filepath.Match(f.fold(pat), f.fold(filepath.Clean(p))); err == nil && ok {
					return filepath.Dir(pat)
				}
			}
		}
	}
	return ""
}

// resolvedPatterns are pattern, and pattern with its directory's links
// resolved, as a target's are: a home reached through a link, such as
// macOS's /var under /private, still matches the target a link in it
// leads to.
func resolvedPatterns(pattern string) []string {
	dir := filepath.Dir(pattern)
	if strings.ContainsAny(dir, "*?[") {
		return []string{pattern}
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real == dir {
		return []string{pattern}
	}
	return []string{pattern, filepath.Join(real, filepath.Base(pattern))}
}

// brewRoom is the Homebrew directory, Cellar or Caskroom, a target is
// in; empty if none.
func brewRoom(before func(string) (string, bool)) string {
	for _, room := range []string{"Cellar", "Caskroom"} {
		if _, ok := before(room); ok {
			return room
		}
	}
	return ""
}
