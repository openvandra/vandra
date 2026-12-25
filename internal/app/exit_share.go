package app

import (
	"bytes"
	"context"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// maxExitShare bounds a renewed share as it arrives.
const maxExitShare = 8 << 10

// renewExitShare takes from the Exit at cl, connected as connected, its
// share signed again: when the lender changed when the grant ends, the
// Network keeps the grant without being invited again. An older Exit
// renews none, and the share kept stays.
func (a *App) renewExitShare(ctx context.Context, cl *state.Client, connected *apppb.Exit) {
	b, err := cl.Query(ctx, "exit.renew", nil)
	if err != nil || len(b) > maxExitShare {
		return
	}
	kp, err := a.exitKey(connected.Id)
	if err != nil {
		return
	}
	network := keywire.NetworkID(connected.Host.Network)
	now := time.Now()
	held, err := keywire.VerifyToken(connected.Share, network, now, Domain)
	if err != nil {
		return
	}
	renewed, err := keywire.VerifyToken(b, network, now, Domain)
	if err != nil || !sameExitShare(held, renewed, kp.Public) || renewed.Expires.Equal(held.Expires) {
		return
	}
	_ = a.update(ctx, func(tx state.Tx) error {
		e, err := loadExit(tx, connected.Id)
		if err != nil {
			return err
		}
		// Never revive removal or renew a share another has replaced.
		if e.Removed || !bytes.Equal(e.Share, connected.Share) || !bytes.Equal(e.Host.HostKey, connected.Host.HostKey) || !bytes.Equal(e.Host.Network, connected.Host.Network) {
			return nil
		}
		e.Share = b
		e.ChangedMs = max(now.UnixMilli(), e.ChangedMs+1)
		return a.saveExit(tx, e, nil)
	})
}

// sameExitShare says whether renewed is held signed again: the same share
// of the same lending Node, for this Network's key, with the Exit grant.
func sameExitShare(held, renewed keywire.Token, key keywire.Key) bool {
	return renewed.Kind == keywire.TokenShare && renewed.Share == held.Share && renewed.Node == held.Node && renewed.NodeKey == held.NodeKey &&
		bytes.Equal(renewed.Grant, exitGrantMarker) && renewed.Grantee == (keywire.Grantee{ID: [32]byte(key), Anonymous: true})
}
