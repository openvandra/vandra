package node

import (
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func TestControlPairingAnswers(t *testing.T) {
	for _, allow := range []bool{false, true} {
		p := &pairings{}
		result := waitForAnswer(t, p, "001234", ctx(t))
		action, want := "deny", "denied"
		if allow {
			action, want = "allow", "allowed"
		}
		for _, request := range []string{
			"pairing allow 001235", "pairing allow 1234", "pairing allow 0001234",
			"pairing allow 00a234", "pairing deny １２３４５６", "pairing allow 001234 ",
			"pairing approve 001234", "pairing allow", "pairing  allow 001234",
		} {
			if _, err := answerPairing(p, request); err == nil {
				t.Fatalf("invalid request %q accepted", request)
			}
		}
		if len(p.list()) != 1 {
			t.Fatal("invalid request removed a pairing")
		}
		answer, err := answerPairing(p, "pairing "+action+" 001234")
		if err != nil || answer != want {
			t.Fatalf("answer: %q, %v", answer, err)
		}
		if pairingAnswer(t, result) != allow {
			t.Fatal("wrong pairing answer delivered")
		}
		if _, err := answerPairing(p, "pairing allow 001234"); err == nil {
			t.Fatal("pairing answered twice")
		}
	}
}

func TestControlPairingRejectsAmbiguousCode(t *testing.T) {
	p := &pairings{}
	first := waitForAnswer(t, p, "123456", ctx(t))
	second := waitForAnswer(t, p, "123456", ctx(t))
	if _, err := answerPairing(p, "pairing allow 123456"); err == nil || len(p.list()) != 2 {
		t.Fatal("ambiguous code answered a device")
	}
	for _, info := range p.list() {
		p.answer(info.ID, false)
	}
	if pairingAnswer(t, first) || pairingAnswer(t, second) {
		t.Fatal("ambiguous code admitted a device")
	}
}

func TestControlPairingAnswerMayComeBeforeThePairing(t *testing.T) {
	p := &pairings{wait: pairingAppears}
	p.init()
	answered := make(chan error, 1)
	// Typed as the code shows, before the Node lists the pairing.
	go func() {
		_, err := answerPairing(p, "pairing allow 004321")
		answered <- err
	}()
	time.Sleep(50 * time.Millisecond)
	a := p.nk.Approve(ctx(t), keywire.Pairing{Key: keywire.Key{1}, Code: "004321", Request: keywire.PairRequest{Kind: keywire.PairDevice}})
	if err := <-answered; err != nil || !a.Allow {
		t.Fatalf("an answer typed early was lost: %v", err)
	}
}
