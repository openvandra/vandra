package node

import (
	"context"
	"net"
	"sync"

	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/vandra/internal/app"
)

type nodeHooks struct {
	devices    func([]app.DeviceInfo)
	pairings   func([]app.PairingInfo)
	ready      func(app.Devices)
	nodesReady func(*appNodes)
	https      func(app.HTTPSInfo)
	httpsReady func(app.HTTPS)
	lan        func(app.LANInfo)
	lanReady   func(app.LAN)
	lanSetup   func(*lanManager)
	password   func(app.Password, *entry)
	publisher  func(*discovery.Publisher)
	serving    func(net.Addr)
}

func publishState(ctx context.Context, application *app.App, devs *devices, waiting *pairings, cfg Config) {
	// Snapshot inside the publication lock so an older list cannot arrive last.
	var devicesMu, pairingsMu sync.Mutex
	devs.onChange = func() {
		devicesMu.Lock()
		defer devicesMu.Unlock()
		list := devs.info()
		// A Node shutting down has no one left to tell.
		if err := application.SetDevices(ctx, list); err != nil && ctx.Err() == nil {
			cfg.Log.Error("publishing devices failed", "err", err)
		}
		if cfg.hooks != nil && cfg.hooks.devices != nil {
			cfg.hooks.devices(list)
		}
	}
	waiting.onChange = func() {
		pairingsMu.Lock()
		defer pairingsMu.Unlock()
		list := waiting.list()
		// A Node shutting down has no one left to tell.
		if err := application.SetPairings(ctx, list); err != nil && ctx.Err() == nil {
			cfg.Log.Error("publishing pairings failed", "err", err)
		}
		if cfg.hooks != nil && cfg.hooks.pairings != nil {
			cfg.hooks.pairings(list)
		}
	}
	devs.changed()
	waiting.changed()
}

// publishAsync delivers the latest value to fn on a background goroutine so
// a manager's onChange callback triggered inside a state command handler
// never deadlocks calling back into State.Update.
func publishAsync[T any](ctx context.Context, fn func(T)) func(T) {
	ch := make(chan T, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case v := <-ch:
				fn(v)
			}
		}
	}()
	return func(v T) {
		for {
			select {
			case ch <- v:
				return
			default:
				select {
				case <-ch:
				default:
				}
			}
		}
	}
}
