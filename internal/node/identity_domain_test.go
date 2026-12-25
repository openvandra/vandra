package node

import (
	"crypto/ed25519"
	"crypto/sha256"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
)

func TestLegacyVandraIdentity(t *testing.T) {
	dir := t.TempDir()
	id, err := nodekit.NewIdentity(app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	signing := id.Signer().Public()
	network := sha256.Sum256(append([]byte("vandra network v1\x00"), signing[:]...))
	if id.Network != keywire.NetworkID(network) {
		t.Fatal("network differs from legacy Vandra")
	}
	store := &rosterFile{path: filepath.Join(dir, "roster.json")}
	roster, err := keywire.OpenRoster(id.Network, store, time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	if err := roster.Grant(id.Signer(), keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: signing, Noise: id.Keypair.Public, Name: "Legacy"}); err != nil {
		t.Fatal(err)
	}
	for _, record := range roster.Records() {
		message := append([]byte("vandra roster v1\x00"), record[0])
		message = append(message, network[:]...)
		message = append(message, record[97:]...)
		if !ed25519.Verify(ed25519.PublicKey(record[1:33]), message, record[33:97]) {
			t.Fatal("record differs from legacy Vandra signature")
		}
	}
	if err := (&identityStore{dir: dir}).Save(id); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Network != id.Network || loaded.Keypair != id.Keypair || !identityOwner(loaded) {
		t.Fatal("legacy identity changed")
	}
	if _, err := keywire.OpenRoster(id.Network, store, time.Now); err == nil {
		t.Fatal("legacy roster opened under default domain")
	}
}
