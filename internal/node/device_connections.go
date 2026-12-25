package node

import "github.com/openvandra/keywire/go"

// maxLiveConns bounds accepted connections, including multiple per device.
const maxLiveConns = 256

// track bounds live connections and publishes presence.
func (d *devices) track(c *keywire.Conn) bool {
	changed := false
	defer func() {
		if changed {
			d.changed()
		}
	}()
	d.mu.Lock()
	defer d.mu.Unlock()
	key := c.Peer().Key
	if d.liveCount >= maxLiveConns {
		return false
	}
	if d.live[key] == nil {
		d.live[key] = map[*keywire.Conn]struct{}{}
	}
	changed = len(d.live[key]) == 0
	d.live[key][c] = struct{}{}
	d.liveCount++
	go func() {
		<-c.Done()
		d.mu.Lock()
		delete(d.live[key], c)
		d.liveCount--
		offline := len(d.live[key]) == 0
		if offline {
			delete(d.live, key)
		}
		d.mu.Unlock()
		if offline {
			d.changed()
		}
	}()
	return true
}
