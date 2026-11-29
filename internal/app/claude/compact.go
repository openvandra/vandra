package claude

import (
	"context"

	"github.com/Bowl42/vandra/internal/app"
)

// Compact runs Claude Code's context compaction command as a turn.
func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	return a.Turn(ctx, s, app.Prompt{Text: "/compact"}, out)
}
