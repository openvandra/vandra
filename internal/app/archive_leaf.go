package app

import (
	"context"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// Both phases of the device's stop-and-archive flow check the tree.
// A guest may manage only the target, so never name its descendants.
func (a *App) archiveLeaf(tx state.Tx, m *apppb.ArchiveLeaf) error {
	return a.archiveReviewed(tx, &apppb.ArchiveReviewed{SessionId: m.SessionId, CancelOnly: m.CancelOnly})
}

func (a *App) archiveReviewed(tx state.Tx, m *apppb.ArchiveReviewed) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	all, err := a.descendants(tx, s)
	if err != nil {
		return err
	}
	expected := make(map[string]bool, len(m.Descendants))
	for _, id := range m.Descendants {
		expected[id] = true
	}
	matched := 0
	listed := 0
	for _, child := range all {
		if child.Unlisted {
			continue
		}
		listed++
		if expected[child.Id] {
			matched++
		}
	}
	if matched != listed || listed != len(m.Descendants) {
		return &state.Rejection{Code: codeHasDescendants, Message: "The listed descendants do not match this request. Review them before trying again."}
	}
	if m.GetCancelOnly() {
		ctx, cancel := context.WithTimeout(context.Background(), processProviderAsk)
		defer cancel()
		if a.mayWake(ctx, s) {
			return &state.Rejection{Code: codeNotIdle, Message: "This session may wake independently. Let work finish and stop its resting process before archiving."}
		}
		return a.cancel(tx, &apppb.CancelTurn{SessionId: s.Id})
	}
	_, err = a.archiveTree(tx, s, all, true, func(*apppb.Session) error { return nil })
	return err
}
