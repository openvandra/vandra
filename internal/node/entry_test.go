package node

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app"
)

// passwordNode starts a Node taking knocks on one fake local-network
// address, and gives that address and its password's setter and checker.
func passwordNode(t *testing.T) (*running, *publications, string, app.Password, *entry) {
	t.Helper()
	var set app.Password
	var e *entry
	n, published, lan := knockingNodeWith(t, func(h *nodeHooks) {
		h.password = func(s app.Password, en *entry) { set, e = s, en }
	})
	return n, published, strings.Replace(lan, "http://", "ws://", 1) + "ws", set, e
}

func knock(t *testing.T, n *running, url, password string) (keywire.Keypair, error) {
	t.Helper()
	kp, _ := keywire.GenerateKeypair()
	req := keywire.PairRequest{Kind: keywire.PairDevice, Name: "Phone", Data: encodePairData(pairData{OS: "android", Password: password})}
	_, err := client(t, n.network, kp).Pair(ctx(t), url, n.key, nil, req, nil)
	return kp, err
}

func TestAKnockWithTheNodesPasswordIsLetInAtOnce(t *testing.T) {
	n, published, url, set, _ := passwordNode(t)
	if on, err := set.SetPassword("open sesame"); err != nil || !on {
		t.Fatalf("set: %v %v", on, err)
	}
	kp, err := knock(t, n, url, "open sesame")
	if err != nil {
		t.Fatal(err)
	}
	if member, _ := published.manager.Standing(kp.Public.String()); !member {
		t.Fatal("let in by password, yet not a member")
	}
	if len(published.pending()) != 0 {
		t.Fatal("a knock with the password waited for a person")
	}
}

func TestPasswordRefusals(t *testing.T) {
	n, published, url, set, e := passwordNode(t)
	refused := func(why, password string) {
		t.Helper()
		kp, err := knock(t, n, url, password)
		if err == nil {
			t.Fatalf("%s: let in", why)
		}
		if member, _ := published.manager.Standing(kp.Public.String()); member {
			t.Fatalf("%s: a member", why)
		}
		if len(published.pending()) != 0 {
			t.Fatalf("%s: asked a person", why)
		}
	}
	// None set: a knock bringing one is refused, not asked about.
	refused("no password set", "open sesame")
	for _, short := range []string{"short", strings.Repeat("x", maxPassword+1)} {
		if _, err := set.SetPassword(short); !errors.Is(err, app.ErrPassword) {
			t.Fatalf("password of %d bytes: %v", len(short), err)
		}
	}
	if e.enabled() {
		t.Fatal("a refused password was set")
	}
	if _, err := set.SetPassword("open sesame"); err != nil {
		t.Fatal(err)
	}
	refused("wrong password", "open says me")

	// Changed: the old one no longer opens.
	if _, err := set.SetPassword("another one"); err != nil {
		t.Fatal(err)
	}
	refused("old password", "open sesame")

	// Taken away: none opens, and it is gone from the disk.
	if on, err := set.SetPassword(""); err != nil || on {
		t.Fatalf("off: %v %v", on, err)
	}
	refused("password taken away", "another one")
	if again, err := loadEntry(n.dir); err != nil || again.enabled() {
		t.Fatalf("after off, the file says %v %v", again.enabled(), err)
	}
}

func TestWrongPasswordsStopEvenTheRightOneForAMinute(t *testing.T) {
	e, err := loadEntry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	e.now = func() time.Time { return now }
	if err := e.change("open sesame"); err != nil {
		t.Fatal(err)
	}
	for range entryTries {
		if e.check("wrong guess") {
			t.Fatal("a wrong password opened")
		}
	}
	if e.check("open sesame") {
		t.Fatal("the right password opened past the bound")
	}
	now = now.Add(time.Minute)
	if !e.check("open sesame") {
		t.Fatal("the right password refused a minute later")
	}
	// Kept across a restart, as its hash only.
	again, err := loadEntry(e.dir)
	if err != nil || !again.check("open sesame") {
		t.Fatalf("after a restart: %v", err)
	}
}
