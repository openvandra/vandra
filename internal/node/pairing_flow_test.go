package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
)

func TestPairingDenyAndTimeout(t *testing.T) {
	for _, deny := range []bool{true, false} {
		name := "timeout"
		if deny {
			name = "deny"
		}
		t.Run(name, func(t *testing.T) {
			published := &publications{}
			n := startWith(t, shortDir(t), Config{pairTimeout: 2 * time.Second, hooks: published.hooks()})
			kp, _ := keywire.GenerateKeypair()
			c := client(t, n.network, kp)
			attempt := beginPair(t, n, c, n.secret)
			// Publishing sends the latest list, so a deny or timeout that
			// came first would leave the pairing never shown.
			eventually(t, func() bool { return len(published.pending()) == 1 })
			if deny {
				answerCode(t, n.dir, attempt.code, false)
			}
			if conn, err := attempt.finish(t); err == nil {
				_ = conn.Close()
				t.Fatal("unapproved device paired")
			}
			eventually(t, func() bool { return len(published.pending()) == 0 })
			if len(deviceList(t, n.dir)) != 0 {
				t.Fatal("unapproved device saved")
			}
			if err := c.Connect(ctx(t), n.url, n.key); err == nil {
				t.Fatal("unapproved device admitted")
			}
			published.mu.Lock()
			defer published.mu.Unlock()
			found := false
			for _, list := range published.pairings {
				if len(list) == 1 && list[0].Code == attempt.code {
					found = true
				}
			}
			if !found {
				t.Fatal("waiting pairing was not published")
			}
		})
	}
}

func TestPairingBound(t *testing.T) {
	published := &publications{}
	n := startWith(t, shortDir(t), Config{hooks: published.hooks()})
	var attempts []pairingAttempt
	for i := range nodekit.DefaultMaxPairings {
		kp, _ := keywire.GenerateKeypair()
		attempts = append(attempts, beginPair(t, n, client(t, n.network, kp), renewSecret(t, n)))
		eventually(t, func() bool { return len(published.pending()) == i+1 })
	}
	kp, _ := keywire.GenerateKeypair()
	fifth := beginPair(t, n, client(t, n.network, kp), renewSecret(t, n))
	if conn, err := fifth.finish(t); err == nil {
		_ = conn.Close()
		t.Fatal("fifth waiting device accepted")
	}
	if len(published.pending()) != nodekit.DefaultMaxPairings || len(deviceList(t, n.dir)) != 0 {
		t.Fatal("waiting limit changed admitted devices or waiting table")
	}
	for _, info := range published.pending() {
		if !published.manager.AnswerPairing(info.ID, false) {
			t.Fatal("waiting pairing missing")
		}
	}
	for _, attempt := range attempts {
		if _, err := attempt.finish(t); err == nil {
			t.Fatal("denied pairing accepted")
		}
	}
}

func TestInviteSpentWhilePairingWaits(t *testing.T) {
	published := &publications{}
	n := startWith(t, shortDir(t), Config{hooks: published.hooks()})
	kp, _ := keywire.GenerateKeypair()
	first := beginPair(t, n, client(t, n.network, kp), n.secret)
	eventually(t, func() bool { return len(published.pending()) == 1 })
	other, _ := keywire.GenerateKeypair()
	if _, err := client(t, n.network, other).Pair(ctx(t), n.url, n.key, n.secret, keywire.PairRequest{Kind: keywire.PairDevice}, nil); err == nil {
		t.Fatal("spent invite opened a second pairing")
	}
	if len(published.pending()) != 1 {
		t.Fatal("spent invite changed waiting pairings")
	}
	answerCode(t, n.dir, first.code, true)
	conn, err := first.finish(t)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
}

func TestControlPairingCodeValidation(t *testing.T) {
	published := &publications{}
	n := startWith(t, shortDir(t), Config{hooks: published.hooks()})
	kp, _ := keywire.GenerateKeypair()
	attempt := beginPair(t, n, client(t, n.network, kp), n.secret)
	eventually(t, func() bool { return len(published.pending()) == 1 })
	wrong := string('0'+(attempt.code[0]-'0'+1)%10) + attempt.code[1:]
	for _, code := range []string{wrong, "12345", "1234567", "12a456", "１２３４５６", "12 3456", "+12345", attempt.code + " ", attempt.code + "\t"} {
		for _, action := range []string{"allow", "deny"} {
			if _, err := Ask(n.dir, "pairing "+action+" "+code); err == nil {
				t.Fatalf("invalid code %q accepted", code)
			}
		}
	}
	if len(published.pending()) != 1 || len(deviceList(t, n.dir)) != 0 {
		t.Fatal("invalid code changed admission")
	}
	eventually(t, func() bool { return strings.Contains(n.out.String(), "vandra pair allow "+attempt.code) })
	if !strings.Contains(n.out.String(), "device asks to pair") || !strings.Contains(n.out.String(), "Vandra") {
		t.Fatalf("pairing instructions missing: %q", n.out.String())
	}
	answerCode(t, n.dir, attempt.code, false)
	if _, err := attempt.finish(t); err == nil {
		t.Fatal("denied pairing accepted")
	}
	if _, err := Ask(n.dir, "pairing allow "+attempt.code); err == nil {
		t.Fatal("answered code reused")
	}
}

func TestWaitingPairingEndsWithNode(t *testing.T) {
	published := &publications{}
	n := startWith(t, shortDir(t), Config{hooks: published.hooks()})
	kp, _ := keywire.GenerateKeypair()
	attempt := beginPair(t, n, client(t, n.network, kp), n.secret)
	eventually(t, func() bool { return len(published.pending()) == 1 })
	n.stop()
	if _, err := attempt.finish(t); err == nil {
		t.Fatal("pairing outlived node")
	}
	eventually(t, func() bool { return len(published.pending()) == 0 })
}

func TestWaitingPairingEndsWhenDeviceLeaves(t *testing.T) {
	published := &publications{}
	n := startWith(t, shortDir(t), Config{hooks: published.hooks()})
	kp, _ := keywire.GenerateKeypair()
	c := client(t, n.network, kp)
	pairCtx, leave := context.WithCancel(ctx(t))
	done := make(chan error, 1)
	go func() {
		_, err := c.Pair(pairCtx, n.url, n.key, n.secret, keywire.PairRequest{Kind: keywire.PairDevice, Name: "Test device"}, nil)
		done <- err
	}()
	eventually(t, func() bool { return len(published.pending()) == 1 })
	leave()
	if err := <-done; err == nil {
		t.Fatal("pairing completed after the device left")
	}
	eventually(t, func() bool { return len(published.pending()) == 0 })
	if len(deviceList(t, n.dir)) != 0 {
		t.Fatal("device that left was saved")
	}
}
