package app

import (
	"context"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// exitDiscoveryEvery is how often this Node looks whether an Exit is due
// to be listed; it asks only those that are, and the looking is local.
const exitDiscoveryEvery = 10 * time.Second

// exitDiscoveryLoop keeps the Network's listings of its Exits fresh: each
// is asked by one Node for all, as exitDue elects. Three workers bound
// both concurrent connections and pending work, unreachable hosts too.
func (a *App) exitDiscoveryLoop(ctx context.Context) {
	d := &a.exitDiscovery
	d.mu.Lock()
	if d.refresh == nil {
		d.refresh = make(chan string, maxExits)
	}
	if d.wake == nil {
		d.wake = make(chan struct{}, 1)
	}
	wake := d.wake
	refresh := d.refresh
	d.mu.Unlock()
	for {
		var list []string
		_ = a.eachEntity(ctx, exits, func(b []byte) {
			e := &apppb.Exit{}
			if !a.exitOff.Load() && proto.Unmarshal(b, e) == nil && !e.Removed {
				list = append(list, e.Id)
			}
		})
		jobs := make(chan string)
		var workers sync.WaitGroup
		for range 3 {
			workers.Go(func() {
				for id := range jobs {
					_ = a.refreshExitEngines(ctx, id)
				}
			})
		}
		for _, id := range list {
			if !a.claimExitListing(ctx, id) {
				continue
			}
			select {
			case jobs <- id:
			case <-ctx.Done():
			}
		}
		close(jobs)
		workers.Wait()
		d.mu.Lock()
		for id := range d.entries {
			if !slices.Contains(list, id) {
				delete(d.entries, id)
			}
		}
		d.mu.Unlock()
		timer := time.NewTimer(exitDiscoveryEvery + rand.N(exitDiscoveryEvery/2))
	wait:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-wake:
				timer.Stop()
				break wait
			case id := <-refresh:
				if a.claimExitListing(ctx, id) {
					_ = a.refreshExitEngines(ctx, id)
				}
			case <-timer.C:
				break wait
			}
		}
	}
}
