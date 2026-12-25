package app

import "github.com/openvandra/vandra/internal/bridge"

type Engine = bridge.Engine
type BridgeCaller = bridge.BridgeCaller

// BridgeInstructions reports whether the agent includes this machine's global
// instructions in bridged turns. Absence means it does not declare this effect.
type BridgeInstructions interface {
	BridgeGlobalInstructions() bool
}
