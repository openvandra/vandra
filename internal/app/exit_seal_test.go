package app

import (
	"bytes"
	"crypto/sha256"
	"os"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestSealRootConvergence(t *testing.T) {
	a, b := &App{Secrets: t.TempDir()}, &App{Secrets: t.TempDir()}
	first, err := a.sealRoot("exit", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.sealRoot("exit", nil)
	if err != nil {
		t.Fatal(err)
	}
	left, right := sha256.Sum256(first), sha256.Sum256(second)
	want := first
	if bytes.Compare(right[:], left[:]) < 0 {
		want = second
	}
	for node, other := range map[*App][]byte{a: second, b: first} {
		got, err := node.sealRoot("exit", other)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal("did not converge")
		}
		info, err := os.Stat(node.exitKeyPath("exit") + ".seal")
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("root not private")
		}
	}
	key := func(id, session, conv, agent string) []byte {
		turn := &apppb.BridgeTurn{Conversation: conv}
		if err := a.sealTurn(id, &apppb.EngineOpen{Session: session, Agent: agent}, turn); err != nil {
			t.Fatal(err)
		}
		return turn.SealKey
	}
	k := key("exit", "ab", "c", "claude")
	if len(k) != 32 || !bytes.Equal(k, key("exit", "ab", "c", "claude")) || bytes.Equal(k, key("exit", "a", "bc", "claude")) || bytes.Equal(k, key("other", "ab", "c", "claude")) {
		t.Fatal("key scope lost")
	}
	if key("exit", "", "c", "claude") != nil || key("exit", "s", "", "claude") != nil || key("exit", "s", "c", "codex") != nil {
		t.Fatal("unexpected seal key")
	}
}
