package node

import (
	"net"
	"sync"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

type lanHostTestListener struct {
	done chan struct{}
	once sync.Once
}

func (l *lanHostTestListener) Accept() (net.Conn, error) {
	<-l.done
	return nil, net.ErrClosed
}

func (l *lanHostTestListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (*lanHostTestListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(192, 168, 1, 20), Port: 7878}
}

func testLANHostManager(t *testing.T, publish func(app.LANInfo)) (*lanManager, *lanTestNetwork) {
	t.Helper()
	m, n := testLANManager(t, t.TempDir(), publish)
	m.listen = func(string, string) (net.Listener, error) {
		return &lanHostTestListener{done: make(chan struct{})}, nil
	}
	return m, n
}
