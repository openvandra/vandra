package node

import (
	"io"
	"log/slog"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func TestAppPairingKeepsExistingKey(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kp := appKeyForTest(t, d)
	before, err := os.ReadFile(d.appPath)
	if err != nil {
		t.Fatal(err)
	}
	records := d.roster.Records()
	if got := appKeyForTest(t, d); got != kp {
		t.Fatal("changed app key")
	}
	after, _ := os.ReadFile(d.appPath)
	if string(before) != string(after) || !reflect.DeepEqual(records, d.roster.Records()) {
		t.Fatal("unchanged app key rewrote admission or key")
	}
}

func TestAppPairingWriteFailurePreservesDevices(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "new key", true: "renewal"}[existing], func(t *testing.T) {
			d, err := loadTestDevices(t, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			kp, err := loadAppKey(d.appPath)
			if err != nil {
				t.Fatal(err)
			}
			if existing {
				if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: kp.Public, Name: appDeviceName, Expires: d.now().Add(10 * 24 * time.Hour)}); err != nil {
					t.Fatal(err)
				}
			}
			before := d.list()
			restore := failRosterWrites(t, d)
			defer restore()
			if _, err := d.appKey(identity{}, "http://127.0.0.1/", testLog()); err == nil {
				t.Fatal("admitted without persistence")
			}
			if !reflect.DeepEqual(d.list(), before) {
				t.Fatal("failed save changed devices")
			}
		})
	}
}

func TestAppReplacementAtDeviceLimit(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxDevices {
		if err := grantDevice(d, keywire.Key{byte(i), 1}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.appKey(identity{}, "http://127.0.0.1/", testLog()); err == nil {
		t.Fatal("app exceeded member limit")
	}
	if _, err := d.revoke(keywire.Key{0, 1}.String()); err != nil {
		t.Fatal(err)
	}
	kp := appKeyForTest(t, d)
	if len(d.list()) != maxDevices || !deviceByKey(d, kp.Public).App {
		t.Fatal("app did not use freed member slot")
	}
}

func TestAppPairingReplacesAppAndKeepsPlainDevices(t *testing.T) {
	dir := t.TempDir()
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	plainKey := keywire.Key{2}
	if err := grantDevice(d, plainKey); err != nil {
		t.Fatal(err)
	}
	plain := deviceByKey(d, plainKey)
	old := appKeyForTest(t, d)
	if _, err := d.revoke(old.Public.String()); err != nil {
		t.Fatal(err)
	}
	fresh := appKeyForTest(t, d)
	stored, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, devs := range []*devices{d, stored} {
		if len(devs.list()) != 2 || isAdmitted(devs, old.Public) || !isAdmitted(devs, fresh.Public) || deviceByKey(devs, plainKey) != plain || !deviceByKey(devs, fresh.Public).App {
			t.Fatal("app rotation changed wrong devices")
		}
	}
}

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
