package node

import (
	"context"

	"github.com/openvandra/keywire/go/nodekit/netwatch"
)

// follow watches while serving the LAN is wanted. Called with opMu held.
func (m *lanManager) follow(on bool) {
	if on {
		m.watch()
	} else if m.stop != nil {
		m.stop()
		m.stop = nil
	}
}

func (m *lanManager) watch() {
	if m.stop != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.stop, m.done = cancel, make(chan struct{})
	done := m.done
	watcher := netwatch.Watcher{
		Debounce: m.debounce, Poll: m.pollInterval, Fallback: m.fallbackInterval,
		Changed: func() {
			if m.networkChanged != nil {
				m.networkChanged()
			}
			m.rescan()
		},
		Failed: func(err error) { m.log.Warn("watch LAN network failed; polling instead", "err", err) },
	}
	go func() {
		defer close(done)
		watcher.Run(ctx)
	}()
}
