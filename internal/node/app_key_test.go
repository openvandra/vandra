package node

import (
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func appKeyForTest(t *testing.T, d *devices) keywire.Keypair {
	t.Helper()
	if _, err := d.appKey(identity{}, "http://127.0.0.1:7878/", slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	kp, err := loadAppKey(d.appPath)
	if err != nil {
		t.Fatal(err)
	}
	return kp
}

func TestAppKeySurvivesRestartAndRevocationRotates(t *testing.T) {
	dir := t.TempDir()
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	plain := keywire.Key{3}
	if err := grantDevice(d, plain); err != nil {
		t.Fatal(err)
	}
	kp := appKeyForTest(t, d)
	info, err := os.Stat(d.appPath)
	if err != nil || !privateMode(info.Mode()) {
		t.Fatalf("key file: %v, %v", info, err)
	}
	again, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := appKeyForTest(t, again); got != kp || len(again.list()) != 2 || !deviceByKey(again, kp.Public).App {
		t.Fatal("app identity changed after restart")
	}
	if _, err := again.revoke(kp.Public.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.appPath); !os.IsNotExist(err) {
		t.Fatalf("revoked key file remains: %v", err)
	}
	fresh := appKeyForTest(t, again)
	if fresh.Public == kp.Public || isAdmitted(again, kp.Public) || !isAdmitted(again, fresh.Public) {
		t.Fatal("revoked app key kept access or new key refused")
	}
	if len(again.list()) != 2 || deviceByKey(again, plain) != deviceByKey(d, plain) {
		t.Fatal("plain device changed")
	}
}

func TestConcurrentAppKeyRequestsUseOneIdentity(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	answers := make(chan string, 16)
	for range cap(answers) {
		wg.Go(func() {
			answer, err := d.appKey(identity{}, "http://127.0.0.1:7878/", slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Error(err)
			}
			answers <- answer
		})
	}
	wg.Wait()
	close(answers)
	var first string
	for answer := range answers {
		if first == "" {
			first = answer
		}
		if answer != first {
			t.Fatal("concurrent requests returned different keys")
		}
	}
	if len(d.list()) != 1 {
		t.Fatal("concurrent requests added multiple devices")
	}
}

func TestMalformedAppKeyIsRejected(t *testing.T) {
	for _, contents := range []string{
		"{", "null", "{}", `{"private":"aa"}`, `{"private":"` + strings.Repeat("z", 64) + `"}`,
		`{"private":"` + strings.Repeat("01", 32) + `","extra":true}`,
		`{"private":"` + strings.Repeat("01", 32) + `"} {}`,
		strings.Repeat(" ", maxAppKeyFile+1),
	} {
		d, err := loadTestDevices(t, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d.appPath, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := d.appKey(identity{}, "http://127.0.0.1/", slog.Default()); err == nil || len(d.list()) != 0 {
			t.Fatalf("malformed key admitted: %q", contents[:min(len(contents), 80)])
		}
	}
}

func TestAppKeyAdmissionFailureKeepsKeyForRetry(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	restore := failRosterWrites(t, d)
	if _, err := d.appKey(identity{}, "http://127.0.0.1/", slog.Default()); err == nil || len(d.list()) != 0 {
		t.Fatal("failed admission returned a key or admitted a device")
	}
	kp, err := loadAppKey(d.appPath)
	if err != nil {
		t.Fatal(err)
	}
	restore()
	if got := appKeyForTest(t, d); got != kp {
		t.Fatal("retry changed pending key")
	}
}

func TestAppKeyReplacementFailureKeepsOldDeviceUntilRetry(t *testing.T) {
	dir := t.TempDir()
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	old := appKeyForTest(t, d)
	if err := os.Remove(d.appPath); err != nil {
		t.Fatal(err)
	}
	changed, err := loadAppKey(d.appPath)
	if err != nil {
		t.Fatal(err)
	}
	restore := failRosterWrites(t, d)
	if _, err := d.appKey(identity{}, "http://127.0.0.1/", slog.Default()); err == nil {
		t.Fatal("replacement succeeded without persistence")
	}
	stored, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, devs := range []*devices{d, stored} {
		if !isAdmitted(devs, old.Public) || isAdmitted(devs, changed.Public) {
			t.Fatal("failed replacement changed admission")
		}
	}
	restore()
	if got := appKeyForTest(t, d); got != changed || isAdmitted(d, old.Public) {
		t.Fatal("retry did not admit the new app key")
	}
}

func TestOtherNodesAppsListAsApps(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, phone := keywire.Key{7}, keywire.Key{8}
	if err := d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: other, Name: appDeviceName, Expires: d.now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := grantDevice(d, phone); err != nil {
		t.Fatal(err)
	}
	if !deviceByKey(d, other).App || deviceByKey(d, phone).App {
		t.Fatal("another Node's app not told from a device")
	}
}
