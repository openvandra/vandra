package agentfind

import (
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// versionPattern finds a version in what a program says, such as
// "2.1.3 (Claude Code)" or "codex-cli 0.9.0".
var versionPattern = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?(?:[-+][0-9A-Za-z.\-]+)?`)

// launch is how r is run with args: directly, never through a shell. An
// npm shim on Windows runs as what it stands for, its script with node or
// its program, never through cmd.exe, as agentprocess.Command runs it.
// The runtime found for it goes first on the search path it gets.
func launch(r resolved, args ...string) *exec.Cmd {
	var cmd *exec.Cmd
	switch {
	case r.script != "":
		cmd = exec.Command(r.inst.Runtime, append([]string{r.script}, args...)...)
	case r.program != "":
		cmd = exec.Command(r.program, args...)
	default:
		cmd = exec.Command(r.inst.Path, args...)
	}
	var first []string
	if r.inst.Runtime != "" {
		first = append(first, filepath.Dir(r.inst.Runtime))
	}
	cmd.Env = withPath(first...)
	cmd.Dir = neutralDir()
	return cmd
}

// version asks r its version, unless it was asked while its fingerprint
// was the same. At most MaxProbes are asked at once.
func (f *Finder) version(ctx context.Context, r resolved) string {
	f.mu.Lock()
	v, ok := f.versions[r.fingerprint]
	f.mu.Unlock()
	if ok {
		return v
	}
	select {
	case f.probes <- struct{}{}:
	case <-ctx.Done():
		return ""
	}
	defer func() { <-f.probes }()
	out, err := agentprocess.Bounded(ctx, launch(r, "--version"), true, f.probeTimeout, ProbeOutput)
	if ctx.Err() != nil {
		return ""
	}
	if err == nil {
		v = parseVersion(string(out))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.versions) >= maxVersions {
		clear(f.versions)
	}
	f.versions[r.fingerprint] = v
	f.probeRuns++
	return v
}

// VersionOutput asks path for its version by running it with "--version"
// in a neutral directory, returning its bounded output or "" on failure.
func VersionOutput(ctx context.Context, path string) string {
	cmd := exec.Command(path, "--version")
	cmd.Env = withPath(filepath.Dir(path))
	cmd.Dir = neutralDir()
	out, err := agentprocess.Bounded(ctx, cmd, true, ProbeTimeout, ProbeOutput)
	if err != nil {
		return ""
	}
	return string(out)
}

func parseVersion(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if v := versionPattern.FindString(line); v != "" {
			return v
		}
	}
	return ""
}
