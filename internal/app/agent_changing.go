package app

import (
	"sync"

	"github.com/openvandra/vandra/internal/app/internal/agentfind"
)

// changing marks agents and an installation as an operation's to change
// until done is called: until then reconcile neither looks at their
// programs nor starts anything from them, as their files may be half
// replaced.
func (m *manager) changing(agents []string, installation string) (done func()) {
	m.mu.Lock()
	for _, id := range agents {
		m.changingAgents[id]++
	}
	if installation != "" {
		m.changingInstallations[installation]++
	}
	m.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			for _, id := range agents {
				if m.changingAgents[id]--; m.changingAgents[id] == 0 {
					delete(m.changingAgents, id)
				}
			}
			if installation != "" {
				if m.changingInstallations[installation]--; m.changingInstallations[installation] == 0 {
					delete(m.changingInstallations, installation)
				}
			}
		})
	}
}

// changed says an operation is changing agent id, or a program last found
// for it, obs.
func (m *manager) changed(id string, obs []agentfind.Observation) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changingAgents[id] > 0 {
		return true
	}
	for _, o := range obs {
		if m.changingInstallations[o.Installation.GetId()] > 0 {
			return true
		}
	}
	return false
}
