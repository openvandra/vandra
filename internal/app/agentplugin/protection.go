package agentplugin

import (
	"bytes"
	"crypto/rand"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

type engineStorage interface {
	ExitStorage() (root, vault string)
}

func (s *server) identify(out *apppb.PluginInfo) {
	if e, ok := s.agent.(engineStorage); ok {
		s.generation = make([]byte, 16)
		_, _ = rand.Read(s.generation)
		out.PluginGen = s.generation
		out.EngineRoot, _ = e.ExitStorage()
	}
}

func (p *Plugin) ExitIdentity() (agent, root, version string, generation []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.c == nil || p.c.stopped() {
		return p.name, "", "", nil
	}
	return p.name, p.info.GetEngineRoot(), p.init.Version, bytes.Clone(p.info.GetPluginGen())
}

func (s *server) accepts(att *apppb.ExitAttestation) bool {
	if att == nil {
		return true
	}
	e, ok := s.agent.(engineStorage)
	if !ok || len(att.PluginGen) != 16 || !bytes.Equal(att.PluginGen, s.generation) {
		return false
	}
	root, vault := e.ExitStorage()
	if len(att.RootId) != 32 || !bytes.Equal(att.RootId, bridge.RootID(root)) {
		return false
	}
	switch att.Level {
	case apppb.EngineProtection_ENGINE_PROTECTION_PROTECTED_EPHEMERAL:
		return vault == ""
	case apppb.EngineProtection_ENGINE_PROTECTION_AT_REST_SEALED:
		return len(att.VaultId) == 32 && bytes.Equal(att.VaultId, bridge.RootID(vault)) && bridge.WritableVault(vault)
	}
	return false
}
