package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func TestLastSeenWritesAreThrottled(t *testing.T) {
	dir := t.TempDir()
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Millisecond)
	d.now = func() time.Time { return now }
	d.seenInterval = 2 * time.Hour
	key := keywire.Key{1}
	if err := grantDevice(d, key); err != nil {
		t.Fatal(err)
	}
	if d.list()[0].LastSeenMs != 0 {
		t.Fatal("new device was already seen")
	}
	if err := d.seen(key); err != nil {
		t.Fatal(err)
	}
	first, err := os.Stat(d.path)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := loadTestDevices(t, dir)
	if err != nil || stored.list()[0].LastSeenMs != now.UnixMilli() {
		t.Fatalf("first sighting not persisted: %v", err)
	}
	now = now.Add(time.Hour)
	if err := d.seen(key); err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(d.path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(first, second) || !first.ModTime().Equal(second.ModTime()) {
		t.Fatal("connection within interval rewrote the file")
	}
	if d.list()[0].LastSeenMs != now.UnixMilli() {
		t.Fatal("in-memory last seen is stale")
	}
	if err := grantDevice(d, keywire.Key{2}); err != nil {
		t.Fatal(err)
	}
	stored, err = loadTestDevices(t, dir)
	if err != nil || stored.list()[0].LastSeenMs != now.Add(-time.Hour).UnixMilli() {
		t.Fatalf("pairing bypassed throttle: %v", err)
	}
	now = now.Add(time.Hour)
	if err := d.seen(key); err != nil {
		t.Fatal(err)
	}
	stored, err = loadTestDevices(t, dir)
	if err != nil || stored.list()[0].LastSeenMs != now.UnixMilli() {
		t.Fatalf("last seen after interval not persisted: %v", err)
	}
}

func TestDevicesWithoutLastSeenAreNeverSeen(t *testing.T) {
	dir := t.TempDir()
	key := keywire.Key{1}

	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := grantDevice(d, key); err != nil {
		t.Fatal(err)
	}
	if got := d.list(); len(got) != 1 || got[0].LastSeenMs != 0 {
		t.Fatalf("devices: %+v", got)
	}
}

func TestDeviceWriteFailuresPreserveAdmission(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := keywire.Key{1}
	if err := grantDevice(d, key); err != nil {
		t.Fatal(err)
	}
	d.path = filepath.Join(d.path, "missing")
	if err := d.seen(key); err == nil {
		t.Fatal("last seen write succeeded at an invalid path")
	}
	if dev := d.list()[0]; dev.LastSeenMs == 0 || d.seenKeys[key].stored != 0 {
		t.Fatalf("failed write lost current last seen or advanced throttle: %+v", dev)
	}
	restore := failRosterWrites(t, d)
	defer restore()
	if _, err := d.revoke(key.String()[:12]); err == nil {
		t.Fatal("revocation succeeded without persistence")
	}
	if !isAdmitted(d, key) {
		t.Fatal("failed revocation removed admission")
	}
	if err := grantDevice(d, keywire.Key{2}); err == nil || len(d.list()) != 1 {
		t.Fatalf("failed pairing changed devices: %v", err)
	}
}

func TestDeviceLimit(t *testing.T) {
	dir := t.TempDir()
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxDevices {
		if err := grantDevice(d, keywire.Key{byte(i), 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := grantDevice(d, keywire.Key{2, 2}); err == nil {
		t.Fatal("pair beyond limit")
	}
	stored, err := loadTestDevices(t, dir)
	if err != nil || len(stored.list()) != maxDevices {
		t.Fatalf("full roster: %v", err)
	}
	seen := map[string]int64{}
	for i := range maxDevices + 1 {
		seen[keywire.Key{byte(i), byte(i/256 + 1)}.String()] = 1
	}
	b, _ := json.Marshal(seen)
	if err := os.WriteFile(d.path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTestDevices(t, dir); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("load beyond seen limit: %v", err)
	}
}

func TestDevicesFileSizeIsBounded(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "seen.json"), []byte(strings.Repeat(" ", maxDevicesFile+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTestDevices(t, dir); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("oversized devices file: %v", err)
	}
}
