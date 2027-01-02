//go:build windows

package acpagent

import (
	"context"

	"github.com/openvandra/vandra/internal/app/acp"
)

type holdsState struct{}

func (a *Agent) heldBusyLocked() bool { return false }

func (a *Agent) heldBusyNativeLocked(string) bool { return false }

// HasHeldTurn reports false on Windows, where detached holders are unused.
func HasHeldTurn(context.Context, string, string, string) bool { return false }

// RetireIdleHeld is a no-op on Windows, where detached holders are unused.
func RetireIdleHeld(context.Context, string, string, string) error { return nil }

// CheckHeldSessionIdle returns nil on Windows, where detached holders are unused.
func CheckHeldSessionIdle(context.Context, string, string, string, string) error { return nil }

func (a *Agent) mcpSocket() (string, error) { return "", nil }

func (a *Agent) startProc(context.Context) (*acp.Process, error) {
	return acp.Start(a.cfg.Command, a)
}

func (a *Agent) adoptHeldLocked(context.Context) (*proc, error) { return nil, nil }

func (a *Agent) syncTag(*proc) {}

func (a *Agent) prepareTurn(*proc, string, turnInfo) {}

func (a *Agent) setTurnPromptID(*proc, string, int64) {}

func (a *Agent) setTurnStartOffset(*proc, string, int64) {}

func (a *Agent) updateTurnLevel(*proc, string, string) {}

func (a *Agent) finishTurn(*proc, string) {}

func (a *Agent) turnDetached(context.Context, error) bool { return false }

func (a *Agent) lostTrack(*proc) bool { return false }

func (a *Agent) cleanupHolds() {}

func (a *Agent) clearDetachedLocked() {}
