package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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
	err := a.srv.Update(ctx, func(tx state.Tx) error {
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
		a.exitHideErrors.Store(row.HideEngineErrors)
		return putMessage(tx, exitParticipation, "node", row)
	})
	if err == nil && a.exitOff.Load() {
		a.closeExitConns()
	}
	return err
}

type exitParticipationSetter struct{ a *App }

func (q exitParticipationSetter) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var m apppb.SetExitParticipation
	if proto.Unmarshal(args, &m) != nil {
		return nil, invalid("malformed Exit setting")
	}
	return nil, q.a.setExitParticipation(ctx, m.Off)
}

func (a *App) setExitParticipation(ctx context.Context, off bool) error {
	if a.exitFixed {
		return &state.Rejection{Code: "unavailable", Message: "Exits were set when the Node started"}
	}
	a.exitToggleMu.Lock()
	defer a.exitToggleMu.Unlock()
	if a.ExitHost != nil {
		if err := a.ExitHost.SetEnabled(WithoutTx(ctx), !off); err != nil {
			return err
		}
	}
	err := a.update(ctx, func(tx state.Tx) error {
		row := &apppb.ExitParticipation{Off: off, HideEngineErrors: a.exitHideErrors.Load()}
		if err := putMessage(tx, exitPreference, "node", row); err != nil {
			return err
		}
		return putMessage(tx, exitParticipation, "node", row)
	})
	if err != nil {
		if a.ExitHost != nil {
			_ = a.ExitHost.SetEnabled(WithoutTx(context.WithoutCancel(ctx)), !a.exitOff.Load())
		}
		return err
	}
	a.exitMu.Lock()
	a.exitOff.Store(off)
	var cancels []context.CancelFunc
	if off {
		for call := range a.exitCalls {
			cancels = append(cancels, call.cancel)
		}
	}
	a.exitMu.Unlock()
	if off {
		a.closeExitConns()
	}
	a.exitDiscovery.mu.Lock()
	signal(a.exitDiscovery.wake)
	a.exitDiscovery.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return nil
}
