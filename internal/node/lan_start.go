package node

import (
	"errors"
	"io/fs"
)

func (m *lanManager) start(fixed bool) error {
	m.opMu.Lock()
	enabled := fixed
	var err error
	if !fixed {
		enabled, err = loadLAN(m.dir)
		if errors.Is(err, fs.ErrNotExist) {
			enabled, err = m.byDefault, nil
		}
	}
	m.mu.Lock()
	m.fixed, m.enabled = fixed, enabled
	m.mu.Unlock()
	api := m.apiFixed
	if !api {
		kept, _ := readLAN(m.dir)
		api = kept.API
	}
	m.api.Store(api)
	if err == nil && enabled {
		// Watch first, so that an address coming after the scan finds it.
		m.follow(enabled)
		_, err = m.reconcile(true)
		if m.waitForAddress && err != nil && m.offline(err) {
			m.log.Info("waiting for a LAN address")
			err = nil
		}
	}
	if err != nil {
		m.mu.Lock()
		m.serveError = err.Error()
		m.mu.Unlock()
		m.log.Error("start LAN failed", "err", err)
	}
	m.follow(enabled)
	m.opMu.Unlock()
	m.changed()
	if fixed {
		return err
	}
	return nil
}

// offline tells whether a fixed LAN failed to start for having no
// address, including one gone between listing and binding it, rather
// than for one it cannot bind.
func (m *lanManager) offline(err error) bool {
	if errors.Is(err, errNoLANAddresses) {
		return true
	}
	addresses, listErr := m.eligible()
	return listErr == nil && len(addresses) == 0
}
