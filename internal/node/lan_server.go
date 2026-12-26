package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/bridge"
)

type lanServer struct {
	*http.Server
	listener net.Listener
	done     chan struct{}
	cancel   context.CancelFunc
}

func (m *lanManager) listenAt(addr netip.Addr) (*lanServer, error) {
	ln, err := m.listen("tcp", net.JoinHostPort(addr.String(), m.port))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(m.ctx)
	return &lanServer{
		Server: &http.Server{ErrorLog: bridge.PrivateHTTPLog, Handler: lanGuard(m.handler), ReadHeaderTimeout: readHeaderTimeout,
			BaseContext: func(net.Listener) context.Context { return ctx }},
		listener: ln, done: make(chan struct{}), cancel: cancel,
	}, nil
}

func (m *lanManager) serve(addr netip.Addr, s *lanServer) {
	go func() {
		defer close(s.done)
		err := s.Serve(s.listener)
		if errors.Is(err, http.ErrServerClosed) {
			return
		}
		s.cancel()
		_ = s.Close()
		m.mu.Lock()
		current := m.servers[addr] == s
		if current {
			delete(m.servers, addr)
			m.hostName = ""
			m.serveError = fmt.Sprintf("serve LAN: %v", err)
		}
		m.mu.Unlock()
		if current {
			m.log.Error("serve LAN failed", "address", addr, "err", err)
			m.changed()
		}
	}()
}

func stopLANServers(servers map[netip.Addr]*lanServer) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, s := range servers {
		s.cancel()
		wg.Go(func() {
			_ = s.Shutdown(ctx)
			_ = s.Close()
		})
	}
	wg.Wait()
}
