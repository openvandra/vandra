package agentfind

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

// voltaShim says whether path is one of Volta's shims, which run the
// program of a package Volta installed with the node it pinned.
func (f *Finder) voltaShim(path string) bool {
	bin := join(f.voltaHome(), "bin")
	name := strings.ToLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	return bin != "" && f.key(filepath.Dir(path)) == f.key(bin) && name != "volta" && name != "volta-shim"
}

// resolveVolta resolves a Volta shim to the program it runs, as Volta
// says, and that program to its target and runtime. It is run by its
// shim, and updated by Volta.
func (f *Finder) resolveVolta(ctx context.Context, r resolved, search, native []string) resolved {
	inst := r.inst
	name := strings.TrimSuffix(filepath.Base(inst.Path), filepath.Ext(inst.Path))
	real := f.voltaWhich(ctx, name, search)
	if real == "" || f.voltaShim(real) {
		inst.Availability, inst.Problem = apppb.AgentAvailability_AGENT_AVAILABILITY_INCOMPLETE, "Volta does not say what it runs"
		r.fingerprint = ""
		return r
	}
	// The shim's own directory holds the node Volta pinned, as a shim.
	inner := f.resolve(ctx, real, inst.Found, append([]string{filepath.Dir(inst.Path)}, search...), native, nil)
	inst.Target, inst.Runtime = inner.inst.Target, inner.inst.Runtime
	inst.Availability, inst.Problem = inner.inst.Availability, inner.inst.Problem
	inst.Method, inst.Prefix = apppb.InstallMethod_INSTALL_METHOD_VOLTA, f.voltaHome()
	inst.Writable = writable(inst.Prefix)
	return resolved{inst: inst, fingerprint: inner.fingerprint}
}

// voltaWhich asks Volta, at most MaxProbes programs being asked at once
// and within the bounds of a version probe, which program its shim for
// name runs: asked again only when Volta or its record of name changes.
// Empty if it would not say.
func (f *Finder) voltaWhich(ctx context.Context, name string, search []string) string {
	volta, st := f.lookIn(append([]string{join(f.voltaHome(), "bin")}, search...), "volta")
	if st.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
		return ""
	}
	key := name + "\x00" + st.Fingerprint
	if info, err := os.Stat(filepath.Join(f.voltaHome(), "tools", "user", "bins", name+".json")); err == nil {
		key += fmt.Sprintf("\x00%d %d", info.Size(), info.ModTime().UnixNano())
	}
	f.mu.Lock()
	real, ok := f.volta[key]
	f.mu.Unlock()
	if ok {
		return real
	}
	select {
	case f.probes <- struct{}{}:
	case <-ctx.Done():
		return ""
	}
	defer func() { <-f.probes }()
	r := f.resolve(ctx, volta, apppb.AgentFound_AGENT_FOUND_UNSPECIFIED, search, nil, nil)
	// Asked from a neutral directory, so no project's pins apply.
	out, err := agentprocess.Bounded(ctx, launch(r, "which", name), false, f.probeTimeout, ProbeOutput)
	if ctx.Err() != nil {
		return ""
	}
	real = strings.TrimSpace(string(out))
	if err != nil || strings.ContainsAny(real, "\r\n") || !f.abs(real) {
		real = ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.volta) >= maxVersions {
		clear(f.volta)
	}
	f.volta[key] = real
	return real
}
