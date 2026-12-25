package node

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func TestDevicesComeFromRoster(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := keywire.Key{5}
	expires := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: "Phone", Expires: expires}); err != nil {
		t.Fatal(err)
	}
	other := keywire.NewSigner([32]byte{8})
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: other.Public(), Noise: keywire.Key{8}, Name: "Other node"}); err != nil {
		t.Fatal(err)
	}
	list := d.list()
	member := d.roster.Members()[0]
	if len(list) != 1 || list[0].Key != key.String() || list[0].Name != "Phone" || list[0].PairedMs != int64(member.Seq) || list[0].ExpiresMs != expires.UnixMilli() {
		t.Fatalf("roster devices: %+v", list)
	}
	info := d.info()
	if len(info) != 1 || info[0].Name != "Phone" || info[0].ExpiresMs != expires.UnixMilli() {
		t.Fatalf("app devices: %+v", info)
	}
}

func TestSeenRoundTripAndPruning(t *testing.T) {
	dir := t.TempDir()
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []keywire.Key{{1}, {2}} {
		if err := grantDevice(d, key); err != nil {
			t.Fatal(err)
		}
		if err := d.seen(key); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if deviceByKey(stored, keywire.Key{1}).LastSeenMs != deviceByKey(d, keywire.Key{1}).LastSeenMs {
		t.Fatal("seen did not round trip")
	}
	if _, err := d.revoke(keywire.Key{1}.String()); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	err = d.save()
	d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	stored, err = loadTestDevices(t, dir)
	if err != nil || len(stored.seenKeys) != 1 {
		t.Fatalf("seen not pruned: %v", err)
	}
	// An obsolete admission file has no effect on the roster.
	if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte("malformed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTestDevices(t, dir); err != nil {
		t.Fatal(err)
	}
}

func TestAppKeyRenewsWithoutChangingFile(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	d.now = func() time.Time { return now }
	kp := appKeyForTest(t, d)
	before, _ := os.ReadFile(d.appPath)
	first := deviceByKey(d, kp.Public)
	now = now.Add(16 * 24 * time.Hour)
	if got := appKeyForTest(t, d); got != kp {
		t.Fatal("renewal changed key")
	}
	after, _ := os.ReadFile(d.appPath)
	renewed := deviceByKey(d, kp.Public)
	if string(before) != string(after) || renewed.ExpiresMs <= first.ExpiresMs || renewed.PairedMs <= first.PairedMs || renewed.Name != "Vandra app" {
		t.Fatal("app renewal did not extend grant while preserving key")
	}
}

func TestAppRevokeClosesLiveDevice(t *testing.T) {
	d, id, err := loadTestDevicesID(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, dial := deviceDialer(t, d, id)
	local, remote := dial()
	if !d.track(local) {
		t.Fatal("tracking failed")
	}
	manager := &appDevices{devs: d}
	if ok, err := manager.Revoke(key.String()); !ok || err != nil {
		t.Fatalf("app revoke: %v", err)
	}
	select {
	case <-remote.Done():
	case <-ctx(t).Done():
		t.Fatal("app revoke left connection live")
	}
}

func TestNodePublishesDirectRosterGrant(t *testing.T) {
	published := &publications{}
	hooks := published.hooks()
	ready := make(chan *appDevices, 1)
	hooks.ready = func(d app.Devices) { ready <- d.(*appDevices) }
	startWith(t, shortDir(t), Config{hooks: hooks})
	d := (<-ready).devs
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: keywire.Key{5}, Name: "Direct grant", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { list := published.paired(); return len(list) == 1 && list[0].Name == "Direct grant" })
}

// Renewing another Node's app must preserve its machine attribution.
func TestAppDevicesShowTheirNode(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other := keywire.NewSigner([32]byte{8})
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: other.Public(), Noise: keywire.Key{8}, Name: "Other node"}); err != nil {
		t.Fatal(err)
	}
	app := keywire.Key{9}
	if err := d.roster.Grant(other, keywire.Grant{Kind: keywire.GrantNode, Name: "Other node", Meta: nodeMeta(app)}); err != nil {
		t.Fatal(err)
	}
	if err := d.roster.Grant(other, keywire.Grant{Kind: keywire.GrantMember, Noise: app, Name: appDeviceName, Meta: osMeta(nodeOS()), Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := d.seen(app); err != nil {
		t.Fatal(err)
	}
	if d.roster.Members()[0].Signer != d.signer.Public() {
		t.Fatal("app was not renewed by this Node")
	}
	if dev := deviceByKey(d, app); !dev.App || dev.OS != nodeOS() || dev.Node != "Other node" || dev.NodeKey != (keywire.Key{8}).String() {
		t.Fatalf("app device %+v", dev)
	}
}

func TestStartupStatesExistingAppsNode(t *testing.T) {
	dir := t.TempDir()
	d, id, err := loadTestDevicesID(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	kp := appKeyForTest(t, d)
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: kp.Public, Name: appDeviceName, Expires: d.now().Add(30 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantNode, Name: id.name(), Meta: []byte("linux")}); err != nil {
		t.Fatal(err)
	}
	id.Roster = d.roster
	again, err := loadDevices(dir, id, newEndpointPublisher(dir, id, slog.Default()))
	if err != nil {
		t.Fatal(err)
	}
	dev := deviceByKey(again, kp.Public)
	if dev.NodeKey != id.Keypair.Public.String() || dev.OS != nodeOS() {
		t.Fatalf("app after startup: %+v", dev)
	}
}

func TestDevicesPreserveRawOSMetadata(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	meta := []byte("ios")
	key := keywire.Key{5}
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: "Phone", Meta: meta, Expires: d.now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if dev := deviceByKey(d, key); dev.OS != "ios" {
		t.Fatalf("device OS = %q, want ios", dev.OS)
	}
}

func TestOSMetadataUsesJSON(t *testing.T) {
	var meta deviceMetadata
	if err := json.Unmarshal(osMeta("ios"), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.OS != "ios" {
		t.Fatalf("JSON OS = %q, want ios", meta.OS)
	}
}

func TestMemberCannotClaimNode(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := keywire.Key{17}
	owner := d.roster.Owners()[0]
	meta := []byte(`{"os":"macos","node":"` + owner.NoiseKey.String() + `","app":"` + key.String() + `"}`)
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: appDeviceName, Meta: meta, Expires: d.now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if dev := deviceByKey(d, key); dev.Node != "" || dev.NodeKey != "" {
		t.Fatalf("forged attribution: %+v", dev)
	}
}

func TestAppOwnerDeclarationFollowsKeyLifecycle(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := appKeyForTest(t, d)
	if err := os.Remove(d.appPath); err != nil {
		t.Fatal(err)
	}
	second := appKeyForTest(t, d)
	if first.Public == second.Public {
		t.Fatal("key did not change")
	}
	if err := d.endpoints.flush(); err != nil {
		t.Fatal(err)
	}
	if got := decodeDeviceMeta(d.roster.Owners()[0].Meta).App; got != second.Public.String() {
		t.Fatalf("owner app = %q", got)
	}
	if _, err := d.revoke(second.Public.String()); err != nil {
		t.Fatal(err)
	}
	if err := d.endpoints.flush(); err != nil {
		t.Fatal(err)
	}
	if got := decodeDeviceMeta(d.roster.Owners()[0].Meta).App; got != "" {
		t.Fatalf("revoked app still declared: %q", got)
	}
}

func TestRawOwnerOSMetadata(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantNode, Name: "Legacy node", Meta: []byte("linux")}); err != nil {
		t.Fatal(err)
	}
	owner := d.roster.Owners()[0]
	if got := metaOS(owner.Meta); got != "linux" {
		t.Fatalf("owner OS = %q", got)
	}
}
