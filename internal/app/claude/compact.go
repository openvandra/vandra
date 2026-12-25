package claude

import (
	"context"

	"github.com/openvandra/vandra/internal/app"
)

// Compact runs Claude Code's context compaction command as a turn.
func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	return a.CompactWithInstructions(ctx, s, out, "")
}

func (a *Agent) CompactWithInstructions(ctx context.Context, s app.SessionRef, out app.Output, instructions string) error {
	text := "/compact"
	if instructions != "" {
		text += " " + instructions
	}
	return a.turn(ctx, s, app.Prompt{Text: text}, out, false)
}
