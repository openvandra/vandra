package app

import (
	"context"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// Both phases of the device's stop-and-archive flow check the tree.
// A guest may manage only the target, so never name its descendants.
func (a *App) archiveLeaf(tx state.Tx, m *apppb.ArchiveLeaf) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	all, err := a.descendants(tx, s)
	if err != nil {
		return err
	}
	for _, child := range all {
		if !child.Unlisted {
			return &state.Rejection{Code: codeHasDescendants, Message: "Archive or move the listed descendants first. No turn was cancelled by this request."}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), processProviderAsk)
	defer cancel()
	if m.GetCancelOnly() {
		if a.mayWake(ctx, s) {
			return &state.Rejection{Code: codeNotIdle, Message: "This session may wake independently. Let work finish and stop its resting process before archiving."}
		}
		return a.cancel(tx, &apppb.CancelTurn{SessionId: s.Id})
	}
	if err := a.archivable(ctx, tx, s); err != nil {
		return err
	}
	return a.unlistOnly(tx, s)
}
