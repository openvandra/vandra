package node

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

// deviceDialer grants a client device and returns a dial that connects it
// to a bare server carrying the devices' roster, yielding the server's
// accepted connection and the client's own, as the old Dial and Accept
// did. keywire keeps one connection per peer, so each dialer serves one
// live connection at a time.
func deviceDialer(t *testing.T, d *devices, id identity) (keywire.Key, func() (*keywire.Conn, *keywire.Conn)) {
	t.Helper()
	clientKey, _ := keywire.GenerateKeypair()
	if err := grantDevice(d, clientKey.Public); err != nil {
		t.Fatal(err)
	}
	serverSink := newConnSink()
	// The Node runs under the key its roster admits as owner, so a device
	// carrying that roster recognizes it; a random key would not be admitted
	// and the device's own Connected would never fire.
	n, err := keywire.New(keywire.Config{Domain: app.Domain, App: appName,
		Network: id.Network, Keypair: id.Keypair, Signer: id.Signer, Roster: d.roster, Limits: keywire.DefaultLimits(),
		Extensions: []keywire.Extension{serverSink.extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(n)
	t.Cleanup(func() { _ = n.Close(); server.Close() })
	// The device's roster holds the records that admit the Node and itself,
	// as a paired device's does, so it recognizes the connection it makes.
	c := memberClient(t, id.Network, clientKey, d.roster.Records())
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	return clientKey.Public, func() (*keywire.Conn, *keywire.Conn) {
		t.Helper()
		if err := c.Connect(ctx(t), url, id.Keypair.Public); err != nil {
			t.Fatal(err)
		}
		remote := connOf(t, c)
		local := serverSink.next(t)
		return local, remote
	}
}

func TestRevokeBeforeTrackingRejectsAcceptedConnection(t *testing.T) {
	d, id, err := loadTestDevicesID(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, dial := deviceDialer(t, d, id)
	local, remote := dial()
	if _, err := d.revoke(key.String()[:12]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-local.Done():
	case <-ctx(t).Done():
		t.Fatal("revoked accepted connection remained open")
	}
	_ = local.Close()
	select {
	case <-remote.Done():
	case <-ctx(t).Done():
		t.Fatal("rejected connection remained open")
	}
}

func TestAppPairingWriteFailureKeepsLiveConnection(t *testing.T) {
	d, id, err := loadTestDevicesID(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, dial := deviceDialer(t, d, id)
	d.mu.Lock()
	d.app = key
	d.mu.Unlock()
	local, remote := dial()
	if !d.track(local) {
		t.Fatal("connection refused")
	}
	restore := failRosterWrites(t, d)
	defer restore()
	newKey := keywire.Key{1}
	if err := grantDevice(d, newKey); err == nil {
		t.Fatal("app pairing succeeded without persistence")
	}
	if !isAdmitted(d, key) || isAdmitted(d, newKey) {
		t.Fatal("failed app pairing changed admission")
	}
	select {
	case <-remote.Done():
		t.Fatal("failed app pairing closed the old connection")
	default:
	}
}
