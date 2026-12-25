package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

var cliNumber = regexp.MustCompile("^[0-9]+[.][0-9]+[.][0-9]+$")

func exitCLIVersion(ctx context.Context, program, id string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "--version")
	cmd.Env = bridge.QuietEnv(os.Environ())
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(out, 256))
	_ = out.Close()
	if cmd.Wait() != nil || err != nil || len(b) == 256 {
		return ""
	}
	v := strings.TrimSpace(string(b))
	if id == "claude" {
		v = strings.TrimSuffix(v, " (Claude Code)")
	} else {
		v = strings.TrimPrefix(v, "codex-cli ")
	}
	if !cliNumber.MatchString(v) {
		return ""
	}
	return v
}

func (e *exitEngines) attest(engine bridge.Engine, a *apppb.ExitAttestation) {
	p, ok := engine.(*agentplugin.Plugin)
	if !ok {
		return
	}
	var root string
	a.Agent, root, a.CliVersion, a.PluginGen = p.ExitIdentity()
	if len(a.PluginGen) == 0 {
		// Not running yet, or restarting: pending, not fallen back; it
		// attests STANDARD, which protected turns refuse.
		return
	}
	if c := e.cli[a.Agent]; c != nil {
		a.CliVersion = c.current()
	}
	a.Build = buildVersion()
	a.CliVerified = a.Agent == "claude" && a.CliVersion == "2.1.318" || a.Agent == "codex" && a.CliVersion == "0.163.0"
	a.Swap = apppb.SwapStatus(apppb.SwapStatus_value["SWAP_STATUS_"+strings.ToUpper(swapStatus())])
	a.PlaintextFallback = !e.protect(a, root)
}

// protect raises a's level as far as the storage it was checked against
// allows, and reports whether that storage is the protected one.
func (e *exitEngines) protect(a *apppb.ExitAttestation, root string) bool {
	if e.ram == nil || len(a.PluginGen) != 16 || len(e.ramID) != 32 || !bytes.Equal(e.ramID, bridge.RootID(e.ram.Path)) || !checkMount(e.ram.Path) {
		return false
	}
	expected := filepath.Join(e.ram.Path, "agents", a.Agent, "engine")
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != expected || root != expected {
		return false
	}
	a.RootId = bridge.RootID(root)
	if len(a.RootId) != 32 || e.lock == nil || !checkVault(e.lock, e.vaultID) {
		return false
	}
	a.VaultId = bytes.Clone(e.vaultID)
	switch a.Agent {
	case "claude":
		if !bridge.WritableVault(filepath.Dir(e.lock.Name())) {
			return false
		}
		a.Level = apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED
	case "codex":
		a.Level = apppb.EngineProtection_ENGINE_PROTECTION_PROTECTED_EPHEMERAL
	}
	return true
}

// refreshStorage records whether each agent runs on the Exit's protected
// storage. Checking writes a probe to the vault, so it runs on start and
// with each refresh, never on a listing, and outside mu.
func (e *exitEngines) refreshStorage() {
	states := map[string]string{}
	for id, p := range e.plugins {
		a := &apppb.ExitAttestation{}
		e.attest(p, a)
		switch {
		case len(a.PluginGen) == 0:
			states[id] = "pending"
		case a.PlaintextFallback:
			states[id] = "fallback"
		}
	}
	e.mu.Lock()
	e.storage = states
	e.mu.Unlock()
}
