package node

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func ownerList(t *testing.T, dir string) []NodeOwner {
	t.Helper()
	answer, err := Ask(dir, "nodes")
	if err != nil {
		t.Fatal(err)
	}
	var owners []NodeOwner
	if err := json.Unmarshal([]byte(answer), &owners); err != nil {
		t.Fatal(err)
	}
	return owners
}

func TestControlOwnerRemoval(t *testing.T) {
	dir := shortDir(t)
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, c := keywire.NewSigner([32]byte{2}), keywire.NewSigner([32]byte{3})
	bKey, _ := keywire.GenerateKeypair()
	grants := []struct {
		signer keywire.Signer
		grant  keywire.Grant
	}{
		{id.Signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: b.Public(), Noise: bKey.Public, Name: "Beta"}},
		{b, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: c.Public(), Noise: keywire.Key{3}, Name: "Gamma"}},
		{b, keywire.Grant{Kind: keywire.GrantMember, Noise: keywire.Key{4}, Name: "Tablet", Expires: time.Now().Add(time.Hour)}},
		{c, keywire.Grant{Kind: keywire.GrantNode, Name: "Gamma", Endpoints: []string{"wss://gamma.example.test/ws"}}},
	}
	for _, g := range grants {
		if err := id.Roster.Grant(g.signer, g.grant); err != nil {
			t.Fatal(err)
		}
	}
	n := start(t, dir)
	list := ownerList(t, dir)
	if len(list) != 3 {
		t.Fatalf("owners: %+v", list)
	}
	for _, owner := range list {
		if owner.Path != "" {
			t.Fatal("offline owner online")
		}
		if owner.Name == "Gamma" && (len(owner.Endpoints) != 1 || owner.Endpoints[0] != "wss://gamma.example.test/ws") {
			t.Fatalf("endpoints: %+v", owner)
		}
	}
	self := id.Signer.Public()
	if _, err := Ask(dir, "nodes remove "+hex.EncodeToString(self[:])); err == nil || !strings.Contains(err.Error(), "this Node") {
		t.Fatalf("self: %v", err)
	}
	for _, prefix := range []string{strings.Repeat("f", 64), "abc", "gggg"} {
		if _, err := Ask(dir, "nodes remove "+prefix); err == nil {
			t.Fatalf("invalid prefix %s accepted", prefix)
		}
	}
	dialerSink := newConnSink()
	dialer, err := keywire.New(keywire.Config{Domain: app.Domain, App: appName, Network: id.Network, Keypair: bKey, Signer: b, Roster: id.Roster, Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{dialerSink.extension()}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dialer.Close() }()
	registerSink(dialer, dialerSink)
	if err := dialer.Connect(ctx(t), n.url, n.key); err != nil {
		t.Fatal(err)
	}
	conn := connOf(t, dialer)
	eventually(t, func() bool {
		for _, owner := range ownerList(t, dir) {
			if owner.Name == "Beta" {
				return owner.Path == "direct" && owner.Via == ""
			}
		}
		return false
	})
	pub := b.Public()
	if answer, err := Ask(dir, "nodes remove "+strings.ToUpper(hex.EncodeToString(pub[:6]))); err != nil || answer != fmt.Sprintf("removed %.12s", hex.EncodeToString(pub[:])) {
		t.Fatalf("remove: %q %v", answer, err)
	}
	select {
	case <-conn.Done():
	case <-ctx(t).Done():
		t.Fatal("removed owner connection stayed open")
	}
	if len(ownerList(t, dir)) != 2 || len(deviceList(t, dir)) != 1 {
		t.Fatal("removal lost dependent grants")
	}
	if err := dialer.Connect(ctx(t), n.url, n.key); err == nil {
		t.Fatal("removed owner readmitted")
	}
	n.stop()
	restored, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Roster.Owners()) != 2 || len(restored.Roster.Members()) != 1 {
		t.Fatal("removal did not persist")
	}
}

func TestOwnerPrefixRefusals(t *testing.T) {
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := id.Signer.Public()
	rootPrefix := hex.EncodeToString(root[:2])
	seen := make(map[string]keywire.Signer)
	var a, b keywire.Signer
	var prefix string
	for i := 0; i < 4096; i++ {
		s := keywire.NewSigner(sha256.Sum256(fmt.Appendf(nil, "synthetic-owner-%d", i)))
		p := s.Public()
		prefix = hex.EncodeToString(p[:2])
		if prefix == rootPrefix {
			continue
		}
		if prev, ok := seen[prefix]; ok {
			a, b = prev, s
			break
		}
		seen[prefix] = s
	}
	if a.Public() == [32]byte{} {
		t.Fatal("no synthetic prefix collision")
	}
	for i, s := range []keywire.Signer{a, b} {
		if err := id.Roster.Grant(id.Signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: s.Public(), Noise: keywire.Key{byte(i + 2)}, Name: "Owner"}); err != nil {
			t.Fatal(err)
		}
	}
	manager := &nodeOwners{roster: id.Roster, networkID: id.Network, signer: id.Signer}
	for _, tc := range []struct{ prefix, want string }{
		{prefix, "matches 2 owners"},
		{"not-hex", "only hex"},
		{strings.Repeat("f", 64), "no owner matches"},
	} {
		if _, err := manager.remove(tc.prefix); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("prefix %q: %v", tc.prefix, err)
		}
	}
	manager.signer = a
	if _, err := manager.remove(hex.EncodeToString(root[:])); err == nil || !strings.Contains(err.Error(), "genesis") {
		t.Fatalf("genesis: %v", err)
	}
	c := keywire.NewSigner([32]byte{4})
	if err := id.Roster.Grant(a, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: c.Public(), Noise: keywire.Key{4}, Name: "Child"}); err != nil {
		t.Fatal(err)
	}
	manager.signer = c
	target := a.Public()
	if _, err := manager.remove(hex.EncodeToString(target[:])); err == nil || !strings.Contains(err.Error(), "remove it from another Node") {
		t.Fatalf("chain: %v", err)
	}
}
