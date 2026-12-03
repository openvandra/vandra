package app

import (
	"bytes"
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
)

// Authorize keeps Exit grants out of state shortcuts that need not call a
// registered source, including empty log reads. Session shares retain their
// own per-operation authority. Info and version negotiation precede this hook.
func (a *App) Authorize(ctx context.Context, r state.AuthRequest) error {
	if r.Peer.Role != keywire.RoleGuest || r.Peer.Guest == nil || !bytes.Equal(r.Peer.Guest.Grant, exitGrantMarker) {
		return nil
	}
	if (r.Kind == state.KindQuery && r.Name == enginesQuery) || (r.Kind == state.KindOpenChannel && r.Name == bridgeChannel) {
		return a.checkExitPeer(ctx, r.Peer, nil)
	}
	return forbidden()
}
