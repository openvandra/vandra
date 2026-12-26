package agentfind

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

// npmPrefix is npm's global prefix, as the first npm in dirs says, asked
// again only when that npm changes; empty if there is none or it would
// not say.
func (f *Finder) npmPrefix(ctx context.Context, dirs []string) string {
	path, st := f.lookIn(dirs, "npm")
	if st.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
		return ""
	}
	f.mu.Lock()
	known := f.npm
	f.mu.Unlock()
	if known.fingerprint == st.Fingerprint {
		return known.prefix
	}
	r := f.resolve(ctx, path, apppb.AgentFound_AGENT_FOUND_UNSPECIFIED, dirs, nil, nil)
	if r.inst.Availability != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
		return ""
	}
	out, err := agentprocess.Bounded(ctx, launch(r, "prefix", "-g"), false, f.probeTimeout, ProbeOutput)
	if ctx.Err() != nil {
		return ""
	}
	prefix := strings.TrimSpace(string(out))
	if err != nil || !f.abs(prefix) || strings.ContainsAny(prefix, "\r\n") {
		prefix = ""
	} else {
		prefix = filepath.Clean(prefix)
	}
	f.mu.Lock()
	f.npm = npmPrefix{st.Fingerprint, prefix}
	f.mu.Unlock()
	return prefix
}
