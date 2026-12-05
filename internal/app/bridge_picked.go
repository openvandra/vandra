package app

import (
	"context"
	"strings"

	"github.com/Bowl42/keywire/go/state"
)

// longContextName is the suffix by which Claude Code names a model with
// its 1M-token context, as "opus[1m]".
const longContextName = "[1m]"

// pickedName is the model a request of session's asks for, by the name
// picked for session: Claude Code launched with "claude-fable-5-2[1m]"
// asks for "claude-fable-5-2", and with no beta to say so when the model
// needs none, so the name picked would not reach the Node that answers,
// which knows only the names it listed.
func (a *App) pickedName(ctx context.Context, session, model string) string {
	var picked string
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err == nil {
			picked = s.GetModel()
		}
		return nil
	})
	if base, ok := strings.CutSuffix(picked, longContextName); ok && base != "" && base == model {
		return picked
	}
	return model
}
