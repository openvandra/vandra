package node

import (
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app"
)

func TestAppDevicesAnswerInviteAndRevoke(t *testing.T) {
	published := &publications{}
	n := startWith(t, shortDir(t), Config{hooks: published.hooks()})
	manager := published.manager
	if manager == nil {
		t.Fatal("application devices not set")
	}
	if manager.AnswerPairing("unknown", true) {
		t.Fatal("unknown pairing answered")
	}
	if ok, err := manager.Revoke(strings.Repeat("ab", 32)); ok || err != nil {
		t.Fatalf("unknown device: %v, %v", ok, err)
	}
	if len(published.paired()) != 0 || len(published.pending()) != 0 {
		t.Fatal("initial collections not empty")
	}
	before := time.Now()
	links, reach, expires, err := manager.Invite()
	if err != nil || len(links) != 1 || !strings.HasPrefix(links[0], "http://127.0.0.1:") {
		t.Fatalf("invite: %v, %v", links, err)
	}
	if reach != "" {
		t.Fatalf("reach code %q with no relay naming a page", reach)
	}
	if expires.Before(before.Add(inviteTTL)) || expires.After(time.Now().Add(inviteTTL)) {
		t.Fatalf("invite expiry: %v", expires)
	}
	kp, _ := keywire.GenerateKeypair()
	c := client(t, n.network, kp)
	attempt := beginPair(t, n, c, inviteSecret(t, links[0]))
	eventually(t, func() bool { return len(published.pending()) == 1 })
	info := published.pending()[0]
	if info.Key != kp.Public.String() || info.Code != attempt.code || len(info.ID) != 32 || info.StartedMs == 0 || info.ExpiresMs <= info.StartedMs {
		t.Fatalf("published pairing: %+v", info)
	}
	if !manager.AnswerPairing(info.ID, true) || manager.AnswerPairing(info.ID, true) {
		t.Fatal("pairing was not answered exactly once")
	}
	conn, err := attempt.finish(t)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		list := published.paired()
		return len(list) == 1 && list[0].Key == kp.Public.String() && list[0].Online && list[0].LastSeenMs != 0
	})
	if len(published.pending()) != 0 {
		t.Fatal("answered pairing still published")
	}
	_ = conn.Close()
	eventually(t, func() bool { list := published.paired(); return len(list) == 1 && !list[0].Online })
	if err := c.Connect(ctx(t), n.url, n.key); err != nil {
		t.Fatal(err)
	}
	conn = connOf(t, c)
	eventually(t, func() bool { return published.paired()[0].Online })
	if ok, err := manager.Revoke(kp.Public.String()); !ok || err != nil {
		t.Fatalf("revoke: %v, %v", ok, err)
	}
	select {
	case <-conn.Done():
	case <-ctx(t).Done():
		t.Fatal("app revoke left connection open")
	}
	eventually(t, func() bool { return len(published.paired()) == 0 })
	if err := c.Connect(ctx(t), n.url, n.key); err == nil {
		t.Fatal("app revoked device admitted")
	}

	links, _, _, err = manager.Invite()
	if err != nil {
		t.Fatal(err)
	}
	other, _ := keywire.GenerateKeypair()
	denied := beginPair(t, n, client(t, n.network, other), inviteSecret(t, links[0]))
	eventually(t, func() bool { return len(published.pending()) == 1 })
	if !manager.AnswerPairing(published.pending()[0].ID, false) {
		t.Fatal("app denial missing")
	}
	if _, err := denied.finish(t); err == nil {
		t.Fatal("app denied device admitted")
	}
	eventually(t, func() bool { return len(published.pending()) == 0 })
	if len(published.paired()) != 0 {
		t.Fatal("app denied device published")
	}
}

func TestAppDevicesRequiresFullKey(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := keywire.Key{0xab, 0xcd}
	if err := grantDevice(d, key); err != nil {
		t.Fatal(err)
	}
	manager := &appDevices{devs: d, pairings: &pairings{}}
	for _, key := range []string{"abcd", strings.Repeat("g", 64), strings.Repeat("a", 63), strings.Repeat("a", 65)} {
		if ok, err := manager.Revoke(key); ok || err == nil {
			t.Fatalf("malformed full key %q: %v, %v", key, ok, err)
		}
	}
	if ok, err := manager.Revoke(keywire.Key{0xab, 0xcd, 1}.String()); ok || err != nil {
		t.Fatalf("unknown full key: %v, %v", ok, err)
	}
	if !isAdmitted(d, key) {
		t.Fatal("full key revocation matched only a prefix")
	}
	if ok, err := manager.Revoke(strings.ToUpper(key.String())); !ok || err != nil {
		t.Fatalf("valid full key: %v, %v", ok, err)
	}
	if ok, err := manager.Revoke(key.String()); ok || err != nil {
		t.Fatalf("repeated revoke: %v, %v", ok, err)
	}
}

func TestAppDevicesRevokeRotatesAppKey(t *testing.T) {
	d, err := loadTestDevices(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := appKeyForTest(t, d)
	manager := &appDevices{devs: d}
	if ok, err := manager.Revoke(old.Public.String()); !ok || err != nil {
		t.Fatalf("app key revoke: %v, %v", ok, err)
	}
	fresh := appKeyForTest(t, d)
	if old.Public == fresh.Public || isAdmitted(d, old.Public) {
		t.Fatal("revoked app key reused")
	}
}

// An invite opened in the app links to every address the Node serves on,
// all carrying the same secret.
func TestAppDevicesInviteLinksEveryAddress(t *testing.T) {
	cfg := testHTTPSConfig(t)
	writeCertificate(t, cfg, 1, "node.test")
	published := &publications{}
	start(t, shortDir(t), func(c *Config) { c.HTTPS, c.hooks = cfg, published.hooks() })
	links, _, _, err := published.manager.Invite()
	if err != nil || len(links) != 3 || !strings.HasPrefix(links[0], "http://127.0.0.1:") || !strings.HasPrefix(links[1], "https://node.test:") {
		t.Fatalf("invite: %v, %v", links, err)
	}
	// With no Relay page, the official web app opens it, at the Node's
	// HTTPS address, which its page may dial.
	if web := readInvite(t, links[2]); !strings.HasPrefix(links[2], app.WebApp+"/#/") || web.At != readInvite(t, links[1]).At {
		t.Fatalf("web app link: %s", links[2])
	}
	plain, secure := readInvite(t, links[0]), readInvite(t, links[1])
	if plain.ID != secure.ID || plain.At == secure.At {
		t.Fatalf("links carry different invites: %v", links)
	}
}
