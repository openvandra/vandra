package app

import (
	"context"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"math/rand/v2"
	"sync"
	"time"
)

// Discovery timing is independent of routed turns. Three workers bound both
// concurrent connections and pending work, including unreachable hosts.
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
					_, _ = a.refreshExitEngines(ctx, id)
				}
			})
		}
		for _, id := range list {
			select {
			case jobs <- id:
			case <-ctx.Done():
			}
		}
		close(jobs)
		workers.Wait()
		d.mu.Lock()
		for id := range d.entries {
			found := false
			for _, live := range list {
				if live == id {
					found = true
					break
				}
			}
			if !found {
				delete(d.entries, id)
			}
		}
		d.mu.Unlock()
		timer := time.NewTimer(2*time.Minute + time.Duration(rand.Int64N(int64(time.Minute))))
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
				_, _ = a.refreshExitEngines(ctx, id)
			case <-timer.C:
				break wait
			}
		}
	}
}
