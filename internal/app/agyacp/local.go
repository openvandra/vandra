package agyacp

import (
	"context"
	"fmt"
	"os"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/acpagent"
)

// History never imports sessions from the installation shared with the terminal.
// The Node already keeps the sessions created through this plugin.
func (a *Agent) History(context.Context, int) ([]app.Past, error) { return nil, nil }

// Transcript reads only this plugin's recordings, without loading native history.
func (a *Agent) Transcript(s app.SessionRef) app.Transcript {
	native := s.Native
	if native == "" {
		native = s.ID
	}
	return acpagent.SavedTranscript(a.dir, native)
}

// Turn resumes only sessions previously recorded by this plugin.
func (a *Agent) Turn(ctx context.Context, s app.SessionRef, p app.Prompt, out app.Output) error {
	if s.Native != "" {
		if _, err := os.Stat(a.Transcript(s).Path); err != nil {
			return fmt.Errorf("agy-acp: session does not belong to this plugin: %w", err)
		}
	}
	return a.Agent.Turn(ctx, s, p, out)
}
