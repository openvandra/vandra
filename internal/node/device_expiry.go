package node

import "github.com/openvandra/keywire/go"

// closeExpired closes connections whose grant ran out while connected: keywire
// re-checks admission only when the roster changes. It is not run on
// roster changes, where keywire sends revoked peers a final roster
// before closing them.
func (d *devices) closeExpired() {
	var expired []*keywire.Conn
	d.mu.Lock()
	for key, conns := range d.live {
		if _, _, ok := d.roster.Admit(key); !ok {
			for c := range conns {
				expired = append(expired, c)
			}
		}
	}
	d.mu.Unlock()
	for _, c := range expired {
		_ = c.Close()
	}
}
