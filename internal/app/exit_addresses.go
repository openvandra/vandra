package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
)

func (a *App) refreshExitAddresses(ctx context.Context, cl *state.Client, connected *apppb.Exit) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	b, err := cl.Query(ctx, "exit.addresses", nil)
	if err == nil {
		a.applyExitAddresses(ctx, connected, b)
	}
}

func (a *App) applyExitAddresses(ctx context.Context, connected *apppb.Exit, b []byte) {
	if len(b) > 64<<10 {
		return
	}
	var reach exit.Addresses
	if json.Unmarshal(b, &reach) != nil || reach.Validate() != nil {
		return
	}
	_ = a.update(ctx, func(tx state.Tx) error {
		e, err := loadExit(tx, connected.Id)
		if err != nil {
			return err
		}
		// Never revive removal or transfer addresses to a different host identity.
		if e.Removed || !bytes.Equal(e.Share, connected.Share) || !bytes.Equal(e.Host.HostKey, connected.Host.HostKey) || !bytes.Equal(e.Host.Network, connected.Host.Network) {
			return nil
		}
		// An Exit that has no name yet leaves the one it had.
		name := cmp.Or(reach.Name, e.Host.Name)
		if slices.Equal(e.Host.Endpoints, reach.Endpoints) && slices.Equal(e.Host.Relays, reach.Relays) && name == e.Host.Name {
			return nil
		}
		e.Host.Endpoints, e.Host.Relays, e.Host.Name = reach.Endpoints, reach.Relays, name
		e.ChangedMs = max(time.Now().UnixMilli(), e.ChangedMs+1)
		return a.saveExit(tx, e, nil)
	})
}

func (a *App) exitAddressesLoop(ctx context.Context, cl *state.Client, e *apppb.Exit) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.refreshExitAddresses(ctx, cl, e)
		}
	}
}
