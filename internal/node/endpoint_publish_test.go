package node

import (
	"bytes"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/nodekit"
	"github.com/Bowl42/vandra/internal/app"
)

func testEndpointPublisher(t *testing.T) *endpointPublisher {
	t.Helper()
	dir := t.TempDir()
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	id.Name = "Test node"
	return newEndpointPublisher(dir, id, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestEndpointPublicationFileAndSupersededRecord(t *testing.T) {
	p := testEndpointPublisher(t)
	if err := AddEndpoint(p.dir, "http://user.test:7878/"); err != nil {
		t.Fatal(err)
	}
	p.setLAN(app.LANInfo{URLs: []string{"http://node.local:7878/"}})
	if err := p.flush(); err != nil {
		t.Fatal(err)
	}
	want := []string{"ws://user.test:7878/ws", "ws://node.local:7878/ws"}
	if !reflect.DeepEqual(p.id.Roster.Owners()[0].Endpoints, want) {
		t.Fatal("file change was not published")
	}
	if err := p.id.Roster.Grant(p.id.Signer, keywire.Grant{Kind: keywire.GrantNode, Name: "Superseded"}); err != nil {
		t.Fatal(err)
	}
	if err := p.flush(); err != nil {
		t.Fatal(err)
	}
	if owner := p.id.Roster.Owners()[0]; owner.Name != "Test node" || !reflect.DeepEqual(owner.Endpoints, want) {
		t.Fatalf("superseded record not restored: %v", owner)
	}
	saved := p.id.Roster.Records()
	if err := writeFile(filepath.Join(p.dir, "endpoints.json"), []byte("{")); err != nil {
		t.Fatal(err)
	}
	if err := p.flush(); err == nil {
		t.Fatal("invalid file accepted")
	}
	for i, record := range saved {
		if !bytes.Equal(record, p.id.Roster.Records()[i]) {
			t.Fatal("invalid file replaced endpoints")
		}
	}
}

func TestEndpointPublicationKeepsTheNameChosenOnJoining(t *testing.T) {
	p := testEndpointPublisher(t)
	// As joined with a name: the identity holds it, not the machine.
	p.id.Name = "Test node"
	p = newEndpointPublisher(p.dir, p.id, p.log)
	p.setHTTPS(app.HTTPSInfo{URL: "https://first.test/"})
	if err := p.flush(); err != nil {
		t.Fatal(err)
	}
	for _, owner := range p.id.Roster.Owners() {
		if owner.NoiseKey == p.id.Keypair.Public && owner.Name != "Test node" {
			t.Fatalf("published as %q", owner.Name)
		}
	}
}

func TestEndpointPublicationAddsMissingOS(t *testing.T) {
	p := testEndpointPublisher(t)
	if err := p.id.Roster.Grant(p.id.Signer, keywire.Grant{Kind: keywire.GrantNode, Name: "Test node"}); err != nil {
		t.Fatal(err)
	}
	if err := p.flush(); err != nil {
		t.Fatal(err)
	}
	if owner := p.id.Roster.Owners()[0]; metaOS(owner.Meta) != nodeOS() {
		t.Fatalf("published OS = %q, want %q", metaOS(owner.Meta), nodeOS())
	}
}

func TestExitEndpointRefreshKeepsNeutralIdentity(t *testing.T) {
	dir := t.TempDir()
	if err := AddEndpoint(dir, "http://synthetic.test:7878/"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		id, err := loadIdentityFor(dir, nodekit.Self{Name: "Exit"})
		if err != nil {
			t.Fatal(err)
		}
		p := newEndpointPublisher(dir, id, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err := p.flush(); err != nil {
			t.Fatal(err)
		}
		owner := id.Roster.Owners()[0]
		if owner.Name != "Exit" || len(owner.Endpoints) != 1 {
			t.Fatalf("published self: %+v", owner)
		}
	}
}
