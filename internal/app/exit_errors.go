package app

import (
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// ExitHidesEngineErrors says whether this Node's Exit tells borrowers a
// failure only in its own words, not its engine's.
func (a *App) ExitHidesEngineErrors() bool { return a.exitHideErrors.Load() }

type exitErrorsSetter struct{ a *App }

func (q exitErrorsSetter) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := q.a.networkSettingsAuthority(peer); err != nil {
		return nil, err
	}
	var m apppb.SetExitEngineErrors
	if proto.Unmarshal(args, &m) != nil {
		return nil, invalid("malformed Exit setting")
	}
	return nil, q.a.setExitEngineErrors(ctx, m.Hide)
}

// setExitEngineErrors keeps the choice with the saved Exit preference and
// tells a running Exit at once; one that cannot be told now is told on
// the lending loop's next pass.
func (a *App) setExitEngineErrors(ctx context.Context, hide bool) error {
	a.exitMu.Lock()
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		for _, collection := range []string{exitPreference, exitParticipation} {
			row := &apppb.ExitParticipation{}
			b, ok, err := tx.Get(collection, "node")
			if err != nil {
				return err
			}
			if ok {
				if err := proto.Unmarshal(b, row); err != nil {
					return err
				}
			}
			row.HideEngineErrors = hide
			if err := putMessage(tx, collection, "node", row); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		a.exitHideErrors.Store(hide)
	}
	a.exitMu.Unlock()
	if err != nil || a.ExitHost == nil || a.exitOff.Load() {
		return err
	}
	_ = a.syncExitProviders(ctx)
	return nil
}
