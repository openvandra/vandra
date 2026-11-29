package node

import (
	"errors"
	"io/fs"
)

func (m *httpsManager) start(fixed *HTTPSConfig) error {
	m.opMu.Lock()
	var cfg HTTPSConfig
	var err error
	if fixed != nil {
		cfg = *fixed
	} else {
		cfg, err = loadHTTPS(m.dir)
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	m.mu.Lock()
	m.fixed = fixed != nil
	m.cfg = cfg
	m.mu.Unlock()
	if err == nil {
		err = m.replace(cfg)
	}
	if err != nil {
		m.mu.Lock()
		m.serveError = err.Error()
		m.mu.Unlock()
		m.log.Error("start HTTPS failed", "err", err)
	}
	m.opMu.Unlock()
	m.changed()
	if fixed != nil {
		return err
	}
	return nil
}
