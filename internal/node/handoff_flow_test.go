package node

import (
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
)

func TestHandoffLetsOnePhoneInAsTemporary(t *testing.T) {
	cfg := testHTTPSConfig(t)
	writeCertificate(t, cfg, 1, "node.test")
	published := &publications{}
	n := startWith(t, shortDir(t), Config{HTTPS: cfg, hooks: published.hooks()})
	session := strings.Repeat("a", 26)
	id, links, _, err := published.manager.Handoff(session)
	if err != nil || len(links) == 0 {
		t.Fatalf("handoff: %v %v", links, err)
	}
	inv := readInvite(t, links[0])
	if inv.Open != session {
		t.Fatalf("handoff link names no session: %q", links[0])
	}
	secret := inv.Secret
	req := keywire.PairRequest{Kind: keywire.PairDevice, Name: "Phone", Data: encodePairData(pairData{OS: "ios"})}

	phone, _ := keywire.GenerateKeypair()
	if _, err := client(t, n.network, phone).Pair(ctx(t), n.url, n.key, secret, req, nil); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		for _, d := range published.paired() {
			if d.Key == phone.Public.String() {
				return d.Temporary && d.Handoff == id
			}
		}
		return false
	})
	if len(published.pending()) != 0 {
		t.Fatal("a handoff waited for a person")
	}

	other, _ := keywire.GenerateKeypair()
	if _, err := client(t, n.network, other).Pair(ctx(t), n.url, n.key, secret, req, nil); err == nil {
		t.Fatal("a used handoff let a second device in")
	}
	// The pairing invite's secret does not stand in for a handoff's.
	if _, err := client(t, n.network, other).Pair(ctx(t), n.url, n.key, renewSecret(t, n), req, nil); err == nil {
		t.Fatal("a pairing invite let a device in as handed off")
	}
	if member, _ := published.manager.Standing(other.Public.String()); member {
		t.Fatal("a refused device is a member")
	}
}
