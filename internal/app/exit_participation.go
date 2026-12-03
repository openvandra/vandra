package app

import (
	"context"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const exitParticipation = "exit-participation"
const exitPreference = "exit-preference"

func exitUnavailable() error {
	return &state.Rejection{Code: "unavailable", Message: "Exits are off for this Node"}
}

// ConfigureExits loads the local preference before serving. A start flag
// overrides it for this run without replacing the saved preference.
func (a *App) ConfigureExits(ctx context.Context, enabled *bool) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		row := &apppb.ExitParticipation{}
		b, ok, err := tx.Get(exitPreference, "node")
		if err != nil {
			return err
		}
		if ok {
			if err := proto.Unmarshal(b, row); err != nil {
				return err
			}
		}
		a.exitFixed = enabled != nil
		row.Fixed = a.exitFixed
		if enabled != nil {
			row.Off = !*enabled
		}
		a.exitOff.Store(row.Off)
		return putMessage(tx, exitParticipation, "node", row)
	})
}

type exitParticipationSetter struct{ a *App }

func (q exitParticipationSetter) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := q.a.networkSettingsAuthority(peer); err != nil {
		return nil, err
	}
	var m apppb.SetExitParticipation
	if proto.Unmarshal(args, &m) != nil {
		return nil, invalid("malformed Exit setting")
	}
	return nil, q.a.setExitParticipation(ctx, m.Off)
}

func (a *App) setExitParticipation(ctx context.Context, off bool) error {
	a.exitMu.Lock()
	defer a.exitMu.Unlock()
	if a.exitFixed {
		return &state.Rejection{Code: "unavailable", Message: "Exits were set when the Node started"}
	}
	var grants [][16]byte
	if off && a.ShareTokens != nil {
		if err := a.eachEntity(ctx, exitGrants, func(b []byte) {
			g := &apppb.ExitGrant{}
			if proto.Unmarshal(b, g) == nil {
				grants = append(grants, [16]byte(g.Id))
			}
		}); err != nil {
			return err
		}
	}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		row := &apppb.ExitParticipation{Off: off}
		if err := putMessage(tx, exitPreference, "node", row); err != nil {
			return err
		}
		return putMessage(tx, exitParticipation, "node", row)
	})
	if err != nil {
		return err
	}
	a.exitOff.Store(off)
	a.exitDiscovery.mu.Lock()
	signal(a.exitDiscovery.wake)
	a.exitDiscovery.mu.Unlock()
	if off {
		for _, turns := range a.exitTurns {
			for turn := range turns {
				turn.cancel()
			}
		}
		for call := range a.exitCalls {
			call.cancel()
		}
		// Close idle grant connections too; retained grants can reconnect on enable.
		for _, id := range grants {
			a.ShareTokens.CloseGuests(id)
		}
	}
	return nil
}
