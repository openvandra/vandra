package node

import (
	"context"
	"time"

	"github.com/openvandra/keywire/go"
)

const (
	// expiryCheck bounds how long a device whose grant ran out, such as a
	// temporary one after a day, stays connected.
	expiryCheck = time.Minute
)

// watchRoster publishes roster changes and notices grants that lapse.
func (d *devices) watchRoster(ctx context.Context, notify func(), onOwners func()) {
	expiry := time.NewTicker(expiryCheck)
	defer expiry.Stop()
	members := len(d.roster.Members())
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.roster.Changed():
			members = len(d.roster.Members())
			notify()
			d.changed()
			if onOwners != nil {
				onOwners()
			}
		case <-expiry.C:
			d.closeExpired()
			// Lapsing changes no record, so it is noticed here: the
			// published list drops a lapsed member.
			if n := len(d.roster.Members()); n != members {
				members = n
				d.changed()
			}
		}
	}
}

func (d *devices) memberConnected(key keywire.Key) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.live[key]) != 0
}
