package node

import (
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func pairedListenerDevice(t *testing.T, n *running) (*keywire.Network, *keywire.Conn) {
	t.Helper()
	kp, err := keywire.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	c := client(t, n.network, kp)
	conn, err := pairAllowed(t, n, c, n.secret)
	if err != nil {
		t.Fatal(err)
	}
	return c, conn
}

func assertConnectionClosed(t *testing.T, conn *keywire.Conn) {
	t.Helper()
	select {
	case <-conn.Done():
	case <-ctx(t).Done():
		t.Fatal("connection remained open after listener stopped")
	}
}

func assertConnectionOpen(t *testing.T, conn *keywire.Conn) {
	t.Helper()
	select {
	case <-conn.Done():
		t.Fatalf("connection closed: %v", conn.Err())
	case <-time.After(50 * time.Millisecond):
	}
}
