package node

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
)

func TestGenesisIdentityRoundTrip(t *testing.T) {
	dir := t.TempDir()
	first, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var encoded map[string]string
	if err := json.Unmarshal(b, &encoded); err != nil {
		t.Fatal(err)
	}
	if len(encoded) != 3 || len(encoded["signing"]) != 64 || len(encoded["noise"]) != 64 || encoded["private"] != "" {
		t.Fatalf("identity v2: %v", encoded)
	}
	if first.Network != keywire.GenesisNetwork(first.Signer.Public(), app.Domain) {
		t.Fatal("wrong genesis network")
	}
	if len(first.Roster.Records()) != 2 || len(first.Roster.Owners()) != 1 {
		t.Fatal("missing genesis or node record")
	}
	second, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second.Keypair != first.Keypair || second.Signer.Public() != first.Signer.Public() || second.Network != first.Network {
		t.Fatal("identity changed on reload")
	}
	if role, _, ok := second.Roster.Admit(first.Keypair.Public); !ok || role != keywire.RoleOwner {
		t.Fatal("own key not admitted as owner")
	}
	store := &rosterFile{path: filepath.Join(dir, "roster.json")}
	records, err := store.Load()
	if err != nil || len(records) != 2 {
		t.Fatalf("stored genesis: %d %v", len(records), err)
	}
	if err := os.Remove(store.path); err != nil {
		t.Fatal(err)
	}
	repaired, err := loadIdentity(dir)
	if err != nil || len(repaired.Roster.Records()) != 2 {
		t.Fatalf("missing roster repair: %v", err)
	}
}

func TestOldIdentityRefused(t *testing.T) {
	for _, private := range []string{strings.Repeat("01", 32), ""} {
		dir := t.TempDir()
		b, _ := json.Marshal(map[string]string{"private": private, "network": strings.Repeat("02", 32)})
		if err := os.WriteFile(filepath.Join(dir, "identity.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadIdentity(dir); err == nil || !strings.Contains(err.Error(), "earlier version of Vandra; remove identity.json, devices.json and app-device.json") {
			t.Fatalf("old identity: %v", err)
		}
	}
}

func TestIdentityRejectsNetworkMismatch(t *testing.T) {
	dir := t.TempDir()
	if _, err := loadIdentity(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "identity.json")
	b, _ := os.ReadFile(path)
	var f identityFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	f.Network = hex.EncodeToString(make([]byte, 32))
	b, _ = json.Marshal(f)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIdentity(dir); err == nil || !strings.Contains(err.Error(), "not an owner") {
		t.Fatalf("network mismatch: %v", err)
	}
}

func TestCleanNodeName(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"", "Node"}, {"\n\t\u0085", "Node"}, {"Test\nNode", "TestNode"}, {"studio.local", "studio"}, {"Studio.LOCAL", "Studio"}, {".local", ".local"}, {"studio.localdomain", "studio.localdomain"}, {strings.Repeat("é", 40), strings.Repeat("é", 32)}, {strings.Repeat("a", 63) + "é", strings.Repeat("a", 63)},
	} {
		if got := cleanNodeName(tc.input); got != tc.want || !utf8.ValidString(got) {
			t.Fatalf("name %q: %q", tc.input, got)
		}
	}
}

func TestIdentityStorePreservesApplicationFields(t *testing.T) {
	dir := t.TempDir()
	id, err := nodekit.NewIdentity(app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	name := "Workshop"
	store := &identityStore{dir: dir, name: &name}
	store.extra.Private = json.RawMessage(`{"reserved":true}`)
	if err := store.Save(id); err != nil {
		t.Fatal(err)
	}
	loaded := &identityStore{dir: dir}
	got, ok, err := loaded.Load()
	if err != nil || !ok || got != id {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	next, err := nodekit.NewIdentity(app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&identityStore{dir: dir}).Save(next); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 5 || string(fields["name"]) != `"Workshop"` || string(fields["private"]) != `{"reserved":true}` {
		t.Fatal("application fields or identity format changed")
	}
}
