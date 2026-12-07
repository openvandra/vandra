package app

import "github.com/Bowl42/vandra/internal/bridge"

type Engine = bridge.Engine
type BridgeCaller = bridge.BridgeCaller
type RecordStore = bridge.RecordStore

// BridgeInstructions reports whether the agent includes this machine's global
// instructions in bridged turns. Absence means it does not declare this effect.
type BridgeInstructions interface {
	BridgeGlobalInstructions() bool
}
