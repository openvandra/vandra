package node

import (
	"bytes"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func TestAppKeyAnswerIsBoundedPKCS8AndLogsOnlyPublicKey(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nodeKey, _ := keywire.GenerateKeypair()
	id := identity{Network: keywire.NetworkID{1}, Keypair: nodeKey}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	line, err := d.appKey(id, "http://127.0.0.1:7878/", log)
	if err != nil {
		t.Fatal(err)
	}
	answer, kp := decodeAppKey(t, line)
	if answer.URL != "http://127.0.0.1:7878/" || answer.Network != hex.EncodeToString(id.Network[:]) || answer.Node != nodeKey.Public.String() {
		t.Fatal("wrong connection details")
	}
	if !isAdmitted(d, kp.Public) {
		t.Fatal("answer key not admitted")
	}
	if !strings.Contains(logs.String(), "app device key made") || !strings.Contains(logs.String(), kp.Public.String()) || strings.Contains(logs.String(), answer.PKCS8) || strings.Contains(logs.String(), hex.EncodeToString(kp.Private[:])) {
		t.Fatal("app key log missing or contains private key")
	}
	before := logs.String()
	if _, err := d.appKey(id, answer.URL, log); err != nil || logs.String() != before {
		t.Fatal("unchanged app key logged as made again")
	}
}

func TestAppKeyFileWriteFailureDoesNotAdmit(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d.appPath += "/missing"
	if _, err := d.appKey(identity{}, "http://127.0.0.1/", slog.Default()); err == nil || len(d.list()) != 0 {
		t.Fatal("key creation failure admitted a device")
	}
}

func TestAppKeyAnswerRecordsAdmitCurrentAndKeepPreviousRevoked(t *testing.T) {
	d, id, err := loadTestDevicesID(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	line, err := d.appKey(id, "http://127.0.0.1:7878/", slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	first, old := decodeAppKey(t, line)
	if len(first.Records) == 0 {
		t.Fatal("answer has no roster")
	}
	if _, err := d.revoke(old.Public.String()); err != nil {
		t.Fatal(err)
	}
	line, err = d.appKey(id, "http://127.0.0.1:7878/", slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	answer, current := decodeAppKey(t, line)
	store := keywire.MemoryRosterStore()
	if err := store.Save(answer.Records); err != nil {
		t.Fatal(err)
	}
	roster, err := keywire.OpenRoster(id.Network, store, d.now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	role, _, ok := roster.Admit(current.Public)
	if !ok || role != keywire.RoleMember {
		t.Fatal("answer records do not admit app key")
	}
	if _, _, ok := roster.Admit(old.Public); ok || !roster.Revoked(old.Public) {
		t.Fatal("previous key is not revoked in answer")
	}
	if _, err := roster.Apply(first.Records); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := roster.Admit(old.Public); ok || !roster.Revoked(old.Public) {
		t.Fatal("old answer restored revoked key")
	}
}
