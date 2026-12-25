package node

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
)

func liveMember(t *testing.T, left time.Duration) (*devices, keywire.Key, *keywire.Conn, *atomic.Int64) {
	t.Helper()
	d, id, err := loadTestDevicesID(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := &atomic.Int64{}
	now.Store(time.Now().UnixMilli())
	d.now = func() time.Time { return time.UnixMilli(now.Load()) }
	key, dial := deviceDialer(t, d, id)
	conn, _ := dial()
	if !d.track(conn) {
		t.Fatal("tracking failed")
	}
	// The dialer granted 30 days; move on until left remain.
	now.Add((nodekit.DefaultMemberLifetime - left).Milliseconds())
	return d, key, conn, now
}

func TestLiveMemberExpiryClosesConnection(t *testing.T) {
	d, key, conn, now := liveMember(t, time.Hour)
	restore := failRosterWrites(t, d)
	defer restore()
	if _, err := d.renewal.Renew(key); err == nil {
		t.Fatal("renewal succeeded without persistence")
	}
	now.Add((2 * time.Hour).Milliseconds())
	d.closeExpired()
	select {
	case <-conn.Done():
	case <-ctx(t).Done():
		t.Fatal("expired member remained connected")
	}
}
