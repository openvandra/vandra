package node

import (
	"os"
	"runtime"
	"testing"
)

func TestAppRevokeWriteFailureRestoresKey(t *testing.T) {
	dir := t.TempDir()
	d, err := loadTestDevices(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	kp := appKeyForTest(t, d)
	restore := failRosterWrites(t, d)
	defer restore()
	if _, err := d.revoke(kp.Public.String()); err == nil {
		t.Fatal("revoke succeeded without persistence")
	}
	back, err := loadAppKey(d.appPath)
	if err != nil || back != kp || !isAdmitted(d, kp.Public) {
		t.Fatalf("failed revoke changed key or admission: %v", err)
	}
	stored, err := loadTestDevices(t, dir)
	if err != nil || !isAdmitted(stored, kp.Public) {
		t.Fatalf("failed revoke changed stored admission: %v", err)
	}
}

func TestAppRevokeKeyMoveFailureKeepsAdmission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a file replaces an empty directory here")
	}
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kp := appKeyForTest(t, d)
	// A non-empty directory cannot replace the temporary backup file.
	if err := os.Remove(d.appPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.appPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := d.revoke(kp.Public.String()); err == nil || !isAdmitted(d, kp.Public) {
		t.Fatal("failed key removal changed admission")
	}
}
