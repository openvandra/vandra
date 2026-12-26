package node

import (
	"slices"
	"sync"

	"github.com/openvandra/vandra/internal/app"
)

type publications struct {
	mu       sync.Mutex
	devices  [][]app.DeviceInfo
	pairings [][]app.PairingInfo
	manager  app.Devices
}

func (p *publications) hooks() *nodeHooks {
	return &nodeHooks{
		devices: func(list []app.DeviceInfo) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.devices = append(p.devices, slices.Clone(list))
		},
		pairings: func(list []app.PairingInfo) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.pairings = append(p.pairings, slices.Clone(list))
		},
		ready: func(manager app.Devices) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.manager = manager
		},
	}
}

func (p *publications) pending() []app.PairingInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.pairings[len(p.pairings)-1])
}

func (p *publications) paired() []app.DeviceInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.devices[len(p.devices)-1])
}
