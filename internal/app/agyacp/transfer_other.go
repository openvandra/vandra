//go:build !linux && !darwin

package agyacp

import (
	"context"

	"github.com/openvandra/vandra/internal/app/acpagent"
)

// AccountSwitchSupported reports false on platforms without isolated account support.
func (a *Agent) AccountSwitchSupported() bool { return false }

// AccountTransfer is unsupported on this platform.
func (a *Agent) AccountTransfer(context.Context, string, string, string) error {
	return errAccountsUnsupported
}

// AccountTransferFinish is unsupported on this platform.
func (a *Agent) AccountTransferFinish(context.Context, string, string, string, bool) error {
	return errAccountsUnsupported
}

func (a *Agent) checkSessionOwner(native, accountID string) (bool, bool) {
	path := acpagent.SavedTranscript(a.dir, native).Path
	owner, exists := acpagent.RecordingAccount(path)
	return exists && owner == accountID, false
}

func (a *Agent) settlePendingOwnership(context.Context, string, string) {}
