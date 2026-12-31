package agyacp

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/agyplan"
)

func (a *Agent) History(ctx context.Context, limit int) ([]app.Past, error) {
	return agyplan.History(ctx, a.cfg.Path, a.dir, a.cfg.Env, limit)
}

// Transcript reads only this plugin's recordings for s's native session,
// without loading native history, checking account ownership, or querying any
// running agy process. Account ownership is enforced by Turn, Compact, and
// Reattach.
func (a *Agent) Transcript(s app.SessionRef) app.Transcript {
	native := s.Native
	if native == "" {
		native = s.ID
	}
	return acpagent.SavedTranscript(a.dir, native)
}

// Turn routes recorded sessions by account. Unrecorded native conversations
// may be imported only from the default login through the public CLI.
func (a *Agent) Turn(ctx context.Context, s app.SessionRef, p app.Prompt, out app.Output) error {
	id, err := accountIDOf(s.Provider)
	if err != nil {
		return err
	}
	if s.Native != "" {
		authorized, settle := a.checkSessionOwner(s.Native, id)
		if !authorized && !a.canImportHistory(ctx, s.Native, id) {
			return errors.New("agy-acp: session does not belong to this account")
		}
		if settle {
			a.settlePendingOwnership(ctx, s.Native, id)
		}
	}
	rt, lock, err := a.runtimeFor(ctx, id, true)
	if err != nil {
		return err
	}
	defer releaseAccount(lock)
	rt.cancelIdleReap()
	return classifyTurnError(rt.id, rt.acp.Turn(ctx, s, p, out))
}

func (a *Agent) canImportHistory(ctx context.Context, native, account string) bool {
	if account != "" {
		return false
	}
	path := acpagent.SavedTranscript(a.dir, native).Path
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		return false
	}
	found, err := agyplan.HasConversation(ctx, a.cfg.Path, a.dir, a.cfg.Env, native)
	if err != nil || !found {
		return false
	}
	// Only the public list's UUIDs reach this path. Never adopt a session whose
	// transfer metadata exists, including a pending transfer or unreadable file.
	_, err = os.Lstat(filepath.Join(a.dir, "transfers", native+".json"))
	return os.IsNotExist(err)
}
