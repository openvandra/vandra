package codex

// BridgeGlobalInstructions discloses Codex's inherited global AGENTS.md;
// its documented configuration cannot disable it for a bridged run.
func (*Agent) BridgeGlobalInstructions() bool { return true }
