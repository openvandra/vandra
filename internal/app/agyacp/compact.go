package agyacp

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
)

func (*Agent) CompactsWithoutChatModel() {}

// Compact has agy summarize s's context by its own /compact on the session's
// chosen account, which, given nothing more, ends the turn once it has.
func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	id, err := accountIDOf(s.Provider)
	if err != nil {
		return err
	}
	if s.Native != "" {
		path := acpagent.SavedTranscript(a.dir, s.Native).Path
		owner, exists := acpagent.RecordingAccount(path)
		if !exists || owner != id {
			return errors.New("agy-acp: session does not belong to this account")
		}
	}
	rt, lock, done, err := a.enterRuntime(ctx, id, true, (*accountRuntime).beginACP)
	if err != nil {
		return err
	}
	defer releaseAccount(lock)
	defer done()
	return classifyTurnError(rt.id, rt.acp.CompactWith(ctx, s, out, "/compact"))
}
