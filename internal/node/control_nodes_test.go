package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/fakeagent"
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
	if _, err := manager.remove(hex.EncodeToString(root[:])); err == nil || !strings.Contains(err.Error(), "this Node") {
		t.Fatalf("genesis self: %v", err)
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
	manager.signer = a
	if answer, err := manager.remove(hex.EncodeToString(root[:6])); err != nil || answer != fmt.Sprintf("removed %.12s", hex.EncodeToString(root[:])) {
		t.Fatalf("genesis removal: %q %v", answer, err)
	}
	if _, err := manager.remove(hex.EncodeToString(root[:])); err == nil || !strings.Contains(err.Error(), "no owner matches") {
		t.Fatalf("second genesis removal: %v", err)
	}
}

func TestControlGenesisOwnerRemoval(t *testing.T) {
	// Genesis Node G creates a Network, adds joined Node B and a paired phone,
	// and seeds the Network name. Node B then removes G via `nodes remove`.
	gDir := shortDir(t)
	gID, err := loadIdentity(gDir)
	if err != nil {
		t.Fatal(err)
	}
	bDir := shortDir(t)
	bSeed := [32]byte{9}
	bSigner := keywire.NewSigner(bSeed)
	bKey, err := keywire.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	phoneKey := keywire.Key{14}
	for _, g := range []keywire.Grant{
		{Kind: keywire.GrantNetwork, Name: "Home"},
		{Kind: keywire.GrantOwnerAdd, Signing: bSigner.Public(), Noise: bKey.Public, Name: "Beta"},
		{Kind: keywire.GrantMember, Noise: phoneKey, Name: "Phone", Expires: time.Now().Add(time.Hour)},
	} {
		if err := gID.Roster.Grant(gID.Signer, g); err != nil {
			t.Fatal(err)
		}
	}
	bName := "Beta"
	bStore := &identityStore{dir: bDir, name: &bName}
	if err := bStore.Save(nodekit.Identity{Keypair: bKey, Seed: bSeed, Network: gID.Network}); err != nil {
		t.Fatal(err)
	}
	bRosterFile := &rosterFile{path: filepath.Join(bDir, "roster.json")}
	if err := bRosterFile.Save(gID.Roster.Records()); err != nil {
		t.Fatal(err)
	}

	bNode := start(t, bDir)
	list := ownerList(t, bDir)
	if len(list) != 2 {
		t.Fatalf("initial owners: %+v", list)
	}

	dialerSink := newConnSink()
	dialer, err := keywire.New(keywire.Config{
		Domain: app.Domain, App: appName, Network: gID.Network,
		Keypair: gID.Keypair, Signer: gID.Signer, Roster: gID.Roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{dialerSink.extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dialer.Close() }()
	registerSink(dialer, dialerSink)
	if err := dialer.Connect(ctx(t), bNode.url, bNode.key); err != nil {
		t.Fatal(err)
	}
	conn := connOf(t, dialer)
	gPub := gID.Signer.Public()
	gHex := hex.EncodeToString(gPub[:])
	eventually(t, func() bool {
		for _, owner := range ownerList(t, bDir) {
			if owner.SigningKey == gHex {
				return owner.Path == "direct" && owner.Via == ""
			}
		}
		return false
	})

	if answer, err := Ask(bDir, "nodes remove "+strings.ToUpper(gHex[:12])); err != nil || answer != fmt.Sprintf("removed %.12s", gHex) {
		t.Fatalf("remove genesis: %q %v", answer, err)
	}
	select {
	case <-conn.Done():
	case <-ctx(t).Done():
		t.Fatal("removed genesis owner connection stayed open")
	}
	after := ownerList(t, bDir)
	if len(after) != 1 || after[0].SigningKey == gHex {
		t.Fatalf("genesis owner remained in nodes list: %+v", after)
	}
	if len(deviceList(t, bDir)) != 1 {
		t.Fatal("genesis removal lost unrelated paired device")
	}
	if err := dialer.Connect(ctx(t), bNode.url, bNode.key); err == nil {
		t.Fatal("removed genesis owner readmitted")
	}
	bNode.stop()

	restored, err := loadIdentity(bDir)
	if err != nil {
		t.Fatal(err)
	}
	if !restored.Roster.Retired() || restored.Roster.Orphaned() {
		t.Fatalf("restored retired=%v orphaned=%v", restored.Roster.Retired(), restored.Roster.Orphaned())
	}
	if len(restored.Roster.Owners()) != 1 || len(restored.Roster.Members()) != 1 {
		t.Fatalf("genesis removal did not persist: owners=%d members=%d", len(restored.Roster.Owners()), len(restored.Roster.Members()))
	}
	if name, ok := restored.Roster.NetworkName(); !ok || name != "Home" {
		t.Fatalf("network name lost after restart: %q %v", name, ok)
	}
	// Once Genesis has synced the retired roster, it must refuse to start again.
	gRosterFile := &rosterFile{path: filepath.Join(gDir, "roster.json")}
	if err := gRosterFile.Save(restored.Roster.Records()); err != nil {
		t.Fatal(err)
	}
	if _, err := loadIdentity(gDir); err == nil {
		t.Fatal("removed genesis Node still opened its identity")
	}
}

func TestRunningGenesisNodeStopsWhenRemoved(t *testing.T) {
	gDir := shortDir(t)
	gID, err := loadIdentity(gDir)
	if err != nil {
		t.Fatal(err)
	}
	bDir := shortDir(t)
	bSeed := [32]byte{19}
	bSigner := keywire.NewSigner(bSeed)
	bKey, err := keywire.GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	if err := gID.Roster.Grant(gID.Signer, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: bSigner.Public(), Noise: bKey.Public, Name: "Beta"}); err != nil {
		t.Fatal(err)
	}
	bName := "Beta"
	bStore := &identityStore{dir: bDir, name: &bName}
	if err := bStore.Save(nodekit.Identity{Keypair: bKey, Seed: bSeed, Network: gID.Network}); err != nil {
		t.Fatal(err)
	}
	bRosterFile := &rosterFile{path: filepath.Join(bDir, "roster.json")}
	if err := bRosterFile.Save(gID.Roster.Records()); err != nil {
		t.Fatal(err)
	}

	bNode := start(t, bDir)
	// Publish Beta's listening address in Genesis's roster so Genesis connects
	// directly to Beta when it starts.
	if err := gID.Roster.Grant(bSigner, keywire.Grant{Kind: keywire.GrantNode, Name: "Beta", Endpoints: []string{bNode.url}}); err != nil {
		t.Fatal(err)
	}

	gCtx, gCancel := context.WithCancel(context.Background())
	t.Cleanup(gCancel)
	gDone := make(chan error, 1)
	go func() {
		gDone <- Run(gCtx, Config{
			Dir:      gDir,
			Listen:   "127.0.0.1:0",
			Agents:   []app.Offered{{ID: "fake", Name: "Fake", Agent: fakeagent.Agent{Dir: t.TempDir()}}},
			Web:      fstest.MapFS{"index.html": {Data: []byte("ui")}},
			Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
			isolated: true,
		})
	}()

	gPub := gID.Signer.Public()
	gHex := hex.EncodeToString(gPub[:])
	eventually(t, func() bool {
		for _, owner := range ownerList(t, bDir) {
			if owner.SigningKey == gHex {
				return owner.Path == "direct"
			}
		}
		return false
	})

	if answer, err := Ask(bDir, "nodes remove "+gHex[:12]); err != nil || answer != fmt.Sprintf("removed %.12s", gHex) {
		t.Fatalf("remove genesis: %q %v", answer, err)
	}
	select {
	case err := <-gDone:
		if err != nil {
			t.Fatalf("running genesis Node stopped with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("running genesis Node did not stop after removal")
	}
	if _, err := loadIdentity(gDir); err == nil {
		t.Fatal("stopped genesis Node still opened its identity after removal")
	}
}
