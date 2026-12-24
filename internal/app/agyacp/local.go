package agyacp

import (
	"context"
	"errors"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/acpagent"
)

// History never imports sessions from the installation shared with the terminal.
// The Node already keeps the sessions created through this plugin.
func (a *Agent) History(context.Context, int) ([]app.Past, error) { return nil, nil }

// Transcript reads only this plugin's recordings belonging to s.Provider's
// account, without loading native history or querying any running agy process.
func (a *Agent) Transcript(s app.SessionRef) app.Transcript {
	id, err := accountIDOf(s.Provider)
	if err != nil {
		return app.Transcript{}
	}
	native := s.Native
	if native == "" {
		native = s.ID
	}
	tr := acpagent.SavedTranscript(a.dir, native)
	if owner, exists := acpagent.RecordingAccount(tr.Path); exists && owner != id {
		return app.Transcript{}
	}
	return tr
}

// Turn resumes only sessions previously recorded by this plugin for the same
// account, routed strictly to the account named by s.Provider (or the default
// login when nil).
func (a *Agent) Turn(ctx context.Context, s app.SessionRef, p app.Prompt, out app.Output) error {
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
	rt, err := a.runtimeFor(ctx, s.Provider)
	if err != nil {
		return err
	}
	rt.cancelIdleReap()
	return classifyTurnError(rt.id, rt.acp.Turn(ctx, s, p, out))
}
