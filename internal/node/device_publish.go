package node

import (
	"encoding/hex"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func (d *devices) changed() {
	if d.onChange != nil {
		d.onChange()
	}
}

func (d *devices) info() []app.DeviceInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := make([]app.DeviceInfo, 0, len(d.live))
	for _, dev := range d.sorted() {
		raw, _ := hex.DecodeString(dev.Key)
		list = append(list, app.DeviceInfo{Key: dev.Key, Name: dev.Name, OS: dev.OS, ExpiresMs: dev.ExpiresMs, PairedMs: dev.PairedMs,
			LastSeenMs: dev.LastSeenMs, App: dev.App, Online: len(d.live[keywire.Key(raw)]) > 0, Temporary: dev.Temporary, Handoff: d.handoffs[keywire.Key(raw)], Node: dev.Node, NodeKey: dev.NodeKey})
	}
	return list
}
