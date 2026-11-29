package node

import (
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/nodekit"
)

// temporaryDevice is a device let in by a handoff at the returned time,
// with the clock under the test's control.
func temporaryDevice(t *testing.T) (*devices, keywire.Key, *time.Time) {
	t.Helper()
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	d.now = func() time.Time { return now }
	key := keywire.Key{9}
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: "Phone", Meta: osMeta("ios"), Expires: now.Add(keywire.TemporaryMember), Temporary: true}); err != nil {
		t.Fatal(err)
	}
	return d, key, &now
}

// A temporary device stays a day from its latest use: connecting, or
// staying connected, renews it; a day away lets it lapse.
func TestTemporaryDeviceLapsesADayAfterUse(t *testing.T) {
	d, key, now := temporaryDevice(t)
	if member, temporary := d.standing(key); !member || !temporary || !isAdmitted(d, key) {
		t.Fatal("a fresh temporary device is not admitted")
	}
	// Within the first renewal check, connecting writes no new grant.
	*now = now.Add(nodekit.DefaultTemporaryEvery - time.Minute)
	before := deviceByKey(d, key).ExpiresMs
	if err := d.seen(key); err != nil {
		t.Fatal(err)
	}
	if deviceByKey(d, key).ExpiresMs != before {
		t.Fatal("a temporary device was renewed within the hour")
	}
	*now = now.Add(keywire.TemporaryMember - time.Hour)
	if err := d.seen(key); err != nil {
		t.Fatal(err)
	}
	if dev := deviceByKey(d, key); !dev.Temporary || dev.ExpiresMs != now.Add(keywire.TemporaryMember).UnixMilli() {
		t.Fatalf("connecting did not renew it for a day: %+v", dev)
	}
	// Connected, it is renewed by the hourly check.
	*now = now.Add(2 * time.Hour)
	d.live[key] = map[*keywire.Conn]struct{}{nil: {}}
	if _, err := d.renewal.Renew(key); err != nil {
		t.Fatal(err)
	}
	delete(d.live, key)
	if dev := deviceByKey(d, key); !dev.Temporary || dev.ExpiresMs != now.Add(keywire.TemporaryMember).UnixMilli() {
		t.Fatalf("staying connected did not renew it: %+v", dev)
	}
	*now = now.Add(keywire.TemporaryMember)
	if member, _ := d.standing(key); member {
		t.Fatal("a temporary device stands a day after its last use")
	}
	*now = now.Add(keywire.TemporaryMember)
	if isAdmitted(d, key) || len(d.list()) != 0 {
		t.Fatal("a lapsed temporary device is still admitted or listed")
	}
	if err := d.seen(key); err != nil || isAdmitted(d, key) {
		t.Fatalf("a lapsed temporary device came back by connecting: %v", err)
	}
}

func TestKeepTemporaryDevice(t *testing.T) {
	d, key, now := temporaryDevice(t)
	*now = now.Add(20 * time.Hour)
	if ok, err := d.keepTemporary(key); !ok || err != nil {
		t.Fatalf("keep: %v %v", ok, err)
	}
	dev := deviceByKey(d, key)
	if dev.Temporary || dev.ExpiresMs != now.Add(nodekit.DefaultMemberLifetime).UnixMilli() {
		t.Fatalf("kept: %+v", dev)
	}
	if ok, _ := d.keepTemporary(key); ok {
		t.Fatal("kept a device that is not temporary")
	}
}

func TestLapsedTemporaryDeviceCannotBeKept(t *testing.T) {
	d, key, now := temporaryDevice(t)
	// Within the roster's grace for clocks, but past its day.
	*now = now.Add(keywire.TemporaryMember)
	if ok, _ := d.keepTemporary(key); ok {
		t.Fatal("a lapsed temporary device was kept")
	}
	if ok, _ := d.keepTemporary(keywire.Key{1}); ok {
		t.Fatal("kept a device that never paired")
	}
}

// Renaming grants the record again under the new name and nothing else:
// a temporary device stays temporary, lapsing when it would have.
func TestRenameDeviceKeepsItsStanding(t *testing.T) {
	d, key, now := temporaryDevice(t)
	before := deviceByKey(d, key)
	*now = now.Add(time.Hour)
	if ok, err := d.rename(key, "Kitchen tablet"); !ok || err != nil {
		t.Fatalf("rename: %v %v", ok, err)
	}
	dev := deviceByKey(d, key)
	if dev.Name != "Kitchen tablet" || !dev.Temporary || dev.ExpiresMs != before.ExpiresMs || dev.OS != "ios" || !isAdmitted(d, key) {
		t.Fatalf("renamed: %+v, was %+v", dev, before)
	}
	if ok, _ := d.rename(keywire.Key{8}, "Nobody"); ok {
		t.Fatal("renamed a device that is no member")
	}
}

// A desktop app is named for the Node that granted it, and keeps the name
// that marks it as an app.
func TestDesktopAppIsNamedByItsNode(t *testing.T) {
	d, _, _ := temporaryDevice(t)
	app := keywire.Key{7}
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: app, Name: appDeviceName, Meta: osMeta("macos"), Expires: d.now().Add(nodekit.DefaultMemberLifetime)}); err != nil {
		t.Fatal(err)
	}
	// A member record no longer names the owner that signed it, so the Node
	// attributes only its own app device, the one it holds the key for.
	d.mu.Lock()
	d.app = app
	d.mu.Unlock()
	owners := d.roster.Owners()
	if len(owners) != 1 || owners[0].Name == "" {
		t.Fatalf("test identity owners: %+v", owners)
	}
	if dev := deviceByKey(d, app); !dev.App || dev.Node != owners[0].Name {
		t.Fatalf("app device: %+v, want the Node %q", dev, owners[0].Name)
	}
	if ok, _ := d.rename(app, "Mine"); ok || deviceByKey(d, app).Name != appDeviceName {
		t.Fatal("a desktop app was renamed")
	}
}
