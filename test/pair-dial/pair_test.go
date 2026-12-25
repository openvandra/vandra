package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestInviteNeedsASecretAndWhereItsNodeIs(t *testing.T) {
	inv := app.InviteLink{Network: [32]byte{1}, Key: [32]byte{2}, Secret: make([]byte, 32), At: "http://node.test:8080"}
	for _, link := range []string{inv.String(), inv.Twin("https://page.test")} {
		if _, _, secret, endpoint, err := parseInvite(link); err != nil || len(secret) != 32 || endpoint != "ws://node.test:8080/ws" {
			t.Fatalf("valid invite: %s %v", endpoint, err)
		}
	}
	knock, nowhere := inv, inv
	knock.Secret, nowhere.At = nil, ""
	for _, link := range []string{"http://node.test#pair=old.format.link", knock.String(), nowhere.String()} {
		if _, _, _, _, err := parseInvite(link); err == nil {
			t.Fatalf("accepted %s", link)
		}
	}
}

func TestLoadRejectsOversizedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device.json")
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", 3<<20+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDevice(path); err == nil {
		t.Fatal("accepted oversized state")
	}
}
