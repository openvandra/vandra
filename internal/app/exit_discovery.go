package app

import (
	"context"
	"sync"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const exitDiscoveryTTL = 5 * time.Minute

type exitDiscoveryEntry struct {
	engines    *apppb.Engines
	success    time.Time
	checked    time.Time
	verified   bool
	generation uint64
	// via is the relay the last connection went through; empty if direct.
	via string
}

type exitDiscovery struct {
	mu      sync.Mutex
	entries map[string]exitDiscoveryEntry
	slots   chan struct{}
	refresh chan string
	wake    chan struct{}
}

func (a *App) cachedExitEngines(ctx context.Context, id string) *apppb.Engines {
	if a.exitOff.Load() {
		return nil
	}
	var e *apppb.Exit
	if err := a.srv.Update(ctx, func(tx state.Tx) error { var err error; e, err = loadExit(tx, id); return err }); err != nil || e.Removed {
		return nil
	}
	if _, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.Now(), Domain); err != nil {
		return nil
	}
	d := &a.exitDiscovery
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.entries[id]
	if !c.verified || time.Since(c.success) >= exitDiscoveryTTL {
		return nil
	}
	return c.engines
}

func (a *App) invalidateExitDiscovery(id string) {
	d := &a.exitDiscovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.entries == nil {
		return
	}
	c, ok := d.entries[id]
	if !ok {
		return
	}
	c.verified = false
	c.generation++
	d.entries[id] = c
	if d.refresh != nil {
		select {
		case d.refresh <- id:
		default:
		}
	}
}

func (a *App) refreshExitEngines(ctx context.Context, id string) ([]byte, error) {
	if a.exitOff.Load() {
		return nil, exitUnavailable()
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var e *apppb.Exit
	if err := a.srv.Update(ctx, func(tx state.Tx) error { var err error; e, err = loadExit(tx, id); return err }); err != nil {
		return nil, err
	}
	if e.Removed {
		a.invalidateExitDiscovery(id)
		return nil, forbidden()
	}
	d := &a.exitDiscovery
	d.mu.Lock()
	if d.slots == nil {
		d.slots = make(chan struct{}, 3)
	}
	slots := d.slots
	generation := d.entries[id].generation
	d.mu.Unlock()
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-slots }()
	cl, closeConn, err := a.exitClient(ctx, id)
	var b []byte
	if err == nil {
		b, err = cl.Query(ctx, enginesQuery, nil)
		closeConn()
	}
	engines := &apppb.Engines{}
	if err == nil {
		err = proto.Unmarshal(b, engines)
		if err == nil && len(engines.Engines) > maxExitEntries {
			err = invalid("invalid Exit engines")
		}
	}
	a.recordExitGrantState(ctx, e, err)
	a.finishExitDiscovery(id, engines, generation, err)
	return b, err
}

// noteExitVia records the path the last connection to Exit id took.
func (a *App) noteExitVia(id, via string) {
	d := &a.exitDiscovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.entries == nil {
		d.entries = make(map[string]exitDiscoveryEntry)
	}
	c, ok := d.entries[id]
	if !ok && len(d.entries) >= maxExits {
		return
	}
	c.via = via
	d.entries[id] = c
}

func (a *App) finishExitDiscovery(id string, engines *apppb.Engines, generation uint64, err error) {
	d := &a.exitDiscovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.entries == nil {
		d.entries = make(map[string]exitDiscoveryEntry)
	}
	c := d.entries[id]
	if c.generation == generation {
		c.verified = err == nil
		c.checked = time.Now()
		if err == nil {
			c.engines = engines
			c.success = time.Now()
		}
		// Removed entries are pruned by the loop; keep the cache bounded even
		// across repeated add/remove operations between timer ticks.
		if _, ok := d.entries[id]; !ok && len(d.entries) >= maxExits {
			for old := range d.entries {
				delete(d.entries, old)
				break
			}
		}
		d.entries[id] = c
	}
}
