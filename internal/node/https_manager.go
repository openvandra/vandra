package node

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"

	"github.com/openvandra/vandra/internal/app"
)

type httpsManager struct {
	ctx        context.Context
	dir        string
	handler    http.Handler
	log        *slog.Logger
	publish    func(app.HTTPSInfo)
	opMu       sync.Mutex
	publishMu  sync.Mutex
	mu         sync.Mutex
	cfg        HTTPSConfig
	server     *httpsServer
	fixed      bool
	closed     bool
	serveError string
}

var _ app.HTTPS = (*httpsManager)(nil)

func newHTTPSManager(ctx context.Context, dir string, handler http.Handler, log *slog.Logger, publish func(app.HTTPSInfo)) *httpsManager {
	return &httpsManager{ctx: ctx, dir: dir, handler: handler, log: log, publish: publish}
}

func (m *httpsManager) SetHTTPS(listen, cert, key string) (app.HTTPSInfo, error) {
	m.opMu.Lock()
	m.mu.Lock()
	fixed, closed := m.fixed, m.closed
	m.mu.Unlock()
	var err error
	switch {
	case fixed:
		err = fmt.Errorf("change HTTPS: %w", app.ErrHTTPSFixed)
	case closed:
		err = errors.New("HTTPS manager is closed")
	default:
		cfg := HTTPSConfig{Listen: listen, CertFile: cert, KeyFile: key}
		if listen == "" {
			cfg = HTTPSConfig{}
		}
		err = m.replace(cfg)
		if err == nil {
			if saveErr := saveHTTPS(m.dir, cfg); saveErr != nil {
				err = fmt.Errorf("persist HTTPS setting: %w", saveErr)
				m.mu.Lock()
				m.serveError = err.Error()
				m.mu.Unlock()
			}
		}
	}
	info := m.Info()
	m.opMu.Unlock()
	m.changed()
	return info, err
}

// replace is serialized by opMu; mu only protects the current snapshot.
func (m *httpsManager) replace(cfg HTTPSConfig) error {
	var r *certificateReloader
	if cfg.Listen != "" {
		if cfg.CertFile == "" || cfg.KeyFile == "" {
			return errors.New("HTTPS listen, certificate and key must be set together")
		}
		var err error
		r, err = newCertificateReloader(&cfg, m.log)
		if err != nil {
			return err
		}
		r.onChange = m.changed
	}
	m.mu.Lock()
	old, oldCfg := m.server, m.cfg
	m.mu.Unlock()
	same := old != nil && cfg.Listen == oldCfg.Listen
	if same {
		m.mu.Lock()
		m.server = nil
		m.mu.Unlock()
		// Certificate changes do not revoke authenticated devices; pairing and
		// revocation govern access. Turn HTTPS off and on to drop connections.
		old.shutdown()
	}
	var next *httpsServer
	if cfg.Listen != "" {
		ctx := m.ctx
		var cancel context.CancelFunc
		if same {
			ctx, cancel = old.ctx, old.cancel
		} else {
			ctx, cancel = context.WithCancel(ctx)
		}
		var err error
		next, err = listenHTTPS(ctx, cancel, cfg, r, m.handler)
		if err != nil {
			if same {
				restored, restoreErr := listenHTTPS(ctx, cancel, oldCfg, old.reloader, m.handler)
				if restoreErr != nil {
					cancel()
					m.log.Error("restore HTTPS failed", "err", restoreErr)
					m.mu.Lock()
					m.serveError = fmt.Sprintf("restore HTTPS: %v", restoreErr)
					m.mu.Unlock()
				} else {
					m.activate(oldCfg, restored)
				}
			} else {
				cancel()
			}
			return err
		}
	}
	m.activate(cfg, next)
	if old != nil && !same {
		old.stop()
	}
	return nil
}

func (m *httpsManager) activate(cfg HTTPSConfig, s *httpsServer) {
	m.mu.Lock()
	m.cfg, m.server, m.serveError = cfg, s, ""
	m.mu.Unlock()
	if s == nil {
		return
	}
	if url, _ := s.reloader.info(s.listener.Addr()); url == "" {
		m.log.Warn("HTTPS certificate has no non-wildcard DNS SAN for invite URLs")
	}
	go func() {
		defer close(s.done)
		err := s.Serve(s.listener)
		if errors.Is(err, http.ErrServerClosed) {
			return
		}
		s.cancel()
		_ = s.Close()
		m.mu.Lock()
		current := m.server == s
		if current {
			m.server, m.serveError = nil, fmt.Sprintf("serve HTTPS: %v", err)
		}
		m.mu.Unlock()
		if current {
			m.log.Error("serve HTTPS failed", "err", err)
			m.changed()
		}
	}()
}

func (m *httpsManager) Info() app.HTTPSInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := app.HTTPSInfo{Listen: m.cfg.Listen, CertFile: m.cfg.CertFile, KeyFile: m.cfg.KeyFile, Fixed: m.fixed, Error: m.serveError}
	if m.server != nil {
		var reloadError string
		info.URL, reloadError = m.server.reloader.info(m.server.listener.Addr())
		if reloadError != "" {
			info.Error = reloadError
		}
	}
	return info
}

func (m *httpsManager) Addr() net.Addr {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.server == nil {
		return nil
	}
	return m.server.listener.Addr()
}

func (m *httpsManager) changed() {
	// Snapshot inside the publication lock so an older setting cannot arrive last.
	m.publishMu.Lock()
	defer m.publishMu.Unlock()
	if m.publish != nil {
		m.publish(m.Info())
	}
}

func (m *httpsManager) Close() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	m.closed = true
	s := m.server
	m.server = nil
	m.mu.Unlock()
	if s != nil {
		s.stop()
	}
}
