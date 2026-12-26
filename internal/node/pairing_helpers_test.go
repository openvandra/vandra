package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

type pairResult struct {
	err error
}

type pairingAttempt struct {
	c      *keywire.Network
	code   string
	result <-chan pairResult
}

func beginPair(t *testing.T, n *running, c *keywire.Network, secret []byte) pairingAttempt {
	return beginPairVia(t, n, c, n.url, secret)
}

// beginPairVia pairs c over url, which may be any listener the Node serves,
// so a test can connect a device through a specific one.
func beginPairVia(t *testing.T, n *running, c *keywire.Network, url string, secret []byte) pairingAttempt {
	t.Helper()
	code := make(chan string, 1)
	result := make(chan pairResult, 1)
	pairCtx := ctx(t)
	go func() {
		_, err := c.Pair(pairCtx, url, n.key, secret, keywire.PairRequest{Kind: keywire.PairDevice, Name: "Test device"}, func(s string) { code <- s })
		result <- pairResult{err: err}
	}()
	select {
	case s := <-code:
		return pairingAttempt{c, s, result}
	case r := <-result:
		select {
		case s := <-code:
			result <- r
			return pairingAttempt{c, s, result}
		default:
		}
		t.Fatalf("pairing failed before showing its code: %v", r.err)
	case <-ctx(t).Done():
		t.Fatal("pairing did not show its code")
	}
	return pairingAttempt{}
}

func (p pairingAttempt) finish(t *testing.T) (*keywire.Conn, error) {
	t.Helper()
	select {
	case r := <-p.result:
		if r.err != nil {
			return nil, r.err
		}
		return connOf(t, p.c), nil
	case <-ctx(t).Done():
		t.Fatal("pairing did not finish")
		return nil, context.DeadlineExceeded
	}
}

func answerCode(t *testing.T, dir, code string, allow bool) {
	t.Helper()
	action, want := "deny", "denied"
	if allow {
		action, want = "allow", "allowed"
	}
	eventually(t, func() bool {
		answer, err := Ask(dir, "pairing "+action+" "+code)
		if err != nil && strings.Contains(err.Error(), "no device is waiting") {
			return false
		}
		if err != nil || answer != want {
			t.Fatalf("answer pairing: %q, %v", answer, err)
		}
		return true
	})
}

func pairAllowed(t *testing.T, n *running, c *keywire.Network, secret []byte) (*keywire.Conn, error) {
	t.Helper()
	p := beginPair(t, n, c, secret)
	answerCode(t, n.dir, p.code, true)
	return p.finish(t)
}

// pairAllowedVia pairs c over url and returns the connection it leaves.
func pairAllowedVia(t *testing.T, n *running, c *keywire.Network, url string, secret []byte) *keywire.Conn {
	t.Helper()
	p := beginPairVia(t, n, c, url, secret)
	answerCode(t, n.dir, p.code, true)
	conn, err := p.finish(t)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func eventually(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if check() {
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("condition did not become true")
		}
	}
}

// readInvite reads an invite link or its twin.
func readInvite(t *testing.T, link string) app.InviteLink {
	t.Helper()
	inv, _, err := app.ParseInviteLink(link)
	if err != nil {
		t.Fatalf("invalid pairing link %q: %v", link, err)
	}
	return inv
}

// inviteOf is the link to n's printed invite, at its address.
func inviteOf(n *running) app.InviteLink {
	at := strings.TrimSuffix(strings.Replace(n.url, "ws", "http", 1), "/ws")
	return app.InviteLink{Network: n.network, ID: [16]byte(n.inviteID), Key: n.key, Secret: n.secret, At: at}
}

func inviteSecret(t *testing.T, link string) []byte {
	t.Helper()
	return readInvite(t, link).Secret
}

func renewSecret(t *testing.T, n *running) []byte {
	t.Helper()
	link, err := Ask(n.dir, "pair")
	if err != nil {
		t.Fatal(err)
	}
	return inviteSecret(t, strings.Fields(link)[0])
}
