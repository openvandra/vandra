package node

import (
	"context"
	"testing"

	"github.com/openvandra/keywire/go"
)

// waitForAnswer starts a pairing waiting for a person through the nodekit
// Pairings the wrapper holds, as keywire's Approve does, and returns the
// channel its allow/deny lands on. nodekit owns the waiting mechanics and
// tests them; this only drives the Vandra wrapper's list and answers.
func waitForAnswer(t *testing.T, p *pairings, code string, wait context.Context) <-chan bool {
	t.Helper()
	if p.nk.Changed == nil {
		// Once: an earlier pairing's Approve may be reading it.
		p.init()
	}
	before := len(p.list())
	result := make(chan bool, 1)
	go func() {
		a := p.nk.Approve(wait, keywire.Pairing{
			Key:     keywire.Key{1},
			Code:    code,
			Request: keywire.PairRequest{Kind: keywire.PairDevice, Data: encodePairData(pairData{OS: "macos"})},
		})
		result <- a.Allow
	}()
	eventually(t, func() bool { return len(p.list()) > before })
	return result
}

func pairingAnswer(t *testing.T, result <-chan bool) bool {
	t.Helper()
	select {
	case allow := <-result:
		return allow
	case <-ctx(t).Done():
		t.Fatal("pairing did not receive an answer")
		return false
	}
}
