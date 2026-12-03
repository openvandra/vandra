package app

import (
	"bytes"
	"context"
	"math"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/exit"
)

// The grant marker separates Exit invites from session shares before either
// authority reads its records. It carries no provider keys or configuration.
var exitGrantMarker = []byte(exit.GrantMarker)

func (a *App) acceptExit(ctx context.Context, q keywire.AcceptRequest) ([]byte, error) {
	a.exitMu.Lock()
	defer a.exitMu.Unlock()
	if a.exitOff.Load() {
		return nil, keywire.ErrRefused
	}
	var token []byte
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		g, r, err := loadExitGrant(tx, hexShare(q.Share))
		if err != nil {
			return keywire.ErrRefused
		}
		now := time.Now().UnixMilli()
		if !exit.GrantAcceptance(g, r.Spent, r.InviteKey, r.Grant, q, time.UnixMilli(now)) || a.ShareTokens == nil {
			return keywire.ErrRefused
		}
		token, err = a.ShareTokens.SignShare(q.Share, q.Grantee, r.Grant, time.UnixMilli(g.ExpiresMs))
		if err != nil {
			return err
		}
		g.Caller = bytes.Clone(q.Grantee.ID[:])
		r.Spent = true
		return saveExitGrant(tx, g, r)
	})
	return token, err
}

func (a *App) admitExit(id [16]byte, grantee keywire.Grantee) ([]byte, time.Time, bool) {
	if a.exitOff.Load() {
		return nil, time.Time{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	var grant []byte
	var expires time.Time
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		g, r, err := loadExitGrant(tx, hexShare(id))
		if err != nil {
			return err
		}
		if !r.Spent || !activeExit(g, time.Now()) || !grantee.Anonymous || !bytes.Equal(g.Caller, grantee.ID[:]) {
			return forbidden()
		}
		grant, expires = bytes.Clone(r.Grant), time.UnixMilli(g.ExpiresMs)
		return nil
	})
	return grant, expires, err == nil
}

func (a *App) isExitGrant(ctx context.Context, id [16]byte) bool {
	var ok bool
	_ = a.srv.Update(ctx, func(tx state.Tx) error { var err error; _, ok, err = tx.Get(exitGrants, hexShare(id)); return err })
	return ok
}

func (b exitAdapter) Begin(ctx context.Context, peer keywire.Peer, open *apppb.EngineOpen) (context.Context, func(*apppb.BridgeUsage), error) {
	if peer.Role != keywire.RoleGuest {
		return ctx, func(*apppb.BridgeUsage) {}, nil
	}
	a := b.a
	a.exitMu.Lock()
	defer a.exitMu.Unlock()
	if err := a.checkExitPeer(ctx, peer, open); err != nil {
		return nil, nil, err
	}
	if a.exitTurns == nil {
		a.exitTurns = make(map[[16]byte]map[*exitTurn]struct{})
	}
	turns := a.exitTurns[peer.Guest.Share]
	if len(turns) >= 64 {
		return nil, nil, busy()
	}
	var expires time.Time
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		g, r, err := loadExitGrant(tx, hexShare(peer.Guest.Share))
		if err != nil {
			return err
		}
		expires = time.UnixMilli(g.ExpiresMs)
		if g.Turns < math.MaxUint64 {
			g.Turns++
		}
		return saveExitGrant(tx, g, r)
	})
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithDeadline(ctx, expires)
	turn := &exitTurn{cancel}
	if turns == nil {
		turns = make(map[*exitTurn]struct{})
		a.exitTurns[peer.Guest.Share] = turns
	}
	turns[turn] = struct{}{}
	return ctx, func(usage *apppb.BridgeUsage) {
		cancel()
		a.exitMu.Lock()
		delete(turns, turn)
		if len(turns) == 0 {
			delete(a.exitTurns, peer.Guest.Share)
		}
		a.exitMu.Unlock()
		if usage == nil {
			return
		}
		recordCtx, done := context.WithTimeout(context.Background(), endTimeout)
		defer done()
		_ = a.srv.Update(recordCtx, func(tx state.Tx) error {
			g, r, err := loadExitGrant(tx, hexShare(peer.Guest.Share))
			if err != nil {
				return err
			}
			g.InputTokens = saturatedTokens(g.InputTokens, usage.Input)
			g.OutputTokens = saturatedTokens(g.OutputTokens, usage.Output)
			return saveExitGrant(tx, g, r)
		})
	}, nil
}

type exitTurn struct{ cancel context.CancelFunc }

func saturatedTokens(total, used int64) int64 {
	used = max(0, used)
	return total + min(used, math.MaxInt64-total)
}
