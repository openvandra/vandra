package agyacp

import (
	"context"

	"github.com/Bowl42/vandra/internal/app"
)

var _ app.Compactor = (*Agent)(nil)

// Compact has agy summarize s's context by its own /compact, which, given
// nothing more, ends the turn once it has.
func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	return a.CompactWith(ctx, s, out, "/compact")
}
