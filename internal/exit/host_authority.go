package exit

import (
	"bytes"
	"context"
	"encoding/hex"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func (h *Host) Accept(ctx context.Context, q keywire.AcceptRequest) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.records[hex.EncodeToString(q.Share[:])]
	if h.tokens == nil || r == nil || !GrantAcceptance(r.Grant, r.Spent, r.InviteKey, []byte(GrantMarker), q, time.Now()) {
		return nil, keywire.ErrRefused
	}
	token, err := h.tokens.SignShare(q.Share, q.Grantee, []byte(GrantMarker), GrantEnd(r.Grant))
	if err != nil {
		return nil, err
	}
	r.Spent = true
	r.Grant.Caller = bytes.Clone(q.Grantee.ID[:])
	if err = h.file.save(h.records); err != nil {
		r.Spent = false
		r.Grant.Caller = nil
		// The replacement may have reached disk; never redeem it again here.
		r.Grant.Revoked = true
		return nil, err
	}
	return token, nil
}
func (h *Host) Admit(id [16]byte, g keywire.Grantee) ([]byte, time.Time, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.records[hex.EncodeToString(id[:])]
	if r == nil || !r.Spent || !ActiveGrant(r.Grant, time.Now()) || !g.Anonymous || !bytes.Equal(r.Grant.Caller, g.ID[:]) {
		return nil, time.Time{}, false
	}
	return []byte(GrantMarker), GrantEnd(r.Grant), true
}
func (h *Host) check(peer keywire.Peer, o *apppb.EngineOpen) (*hostGrant, error) {
	if peer.Guest == nil {
		return nil, refused()
	}
	r := h.records[hex.EncodeToString(peer.Guest.Share[:])]
	if r == nil || !GrantPeer(r.Grant, r.Spent, []byte(GrantMarker), peer, time.Now()) {
		return nil, refused()
	}
	if o == nil {
		return r, nil
	}
	if len(o.Session) > 1024 {
		return nil, refused()
	}
	for _, entry := range r.Grant.Entries {
		if entry.Agent == o.Agent && entry.Provider == o.Provider {
			return r, nil
		}
	}
	return nil, refused()
}

// Renew signs the share of the grant peer holds again, ending as the
// grant now does: what a borrower keeps when its grant's end changed.
func (h *Host) Renew(p keywire.Peer) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, err := h.check(p, nil)
	if err != nil {
		return nil, err
	}
	if h.tokens == nil {
		return nil, refused()
	}
	return h.tokens.SignShare(p.Guest.Share, keywire.Grantee{ID: [32]byte(r.Grant.Caller), Anonymous: true}, []byte(GrantMarker), GrantEnd(r.Grant))
}

func (h *Host) Peer(p keywire.Peer) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.check(p, nil)
	return err
}
func (h *Host) Open(p keywire.Peer, o *apppb.EngineOpen) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.check(p, o)
	return err
}
func (h *Host) Authorize(ctx context.Context, r state.AuthRequest) error {
	if r.Kind == state.KindQuery && (r.Name == "bridge.engines" || r.Name == "exit.addresses" || r.Name == "exit.renew") || r.Kind == state.KindOpenChannel && (r.Name == "bridge.turn" || r.Name == "bridge.resume") {
		return h.Peer(r.Peer)
	}
	return refused()
}
