package app

import (
	"testing"

	keywire "github.com/openvandra/keywire/go"
)

func TestExitConversationScope(t *testing.T) {
	a, _ := keywire.GenerateKeypair()
	b, _ := keywire.GenerateKeypair()
	id := "vandra://synthetic-network/nodes/synthetic-node/sessions/synthetic-session"
	got := exitConversation(a, "session", id)
	if got != exitConversation(a, "session", id) || len(got) != 64 {
		t.Fatal("unstable identity")
	}
	for _, other := range []string{exitConversation(b, "session", id), exitConversation(a, "conversation", id), exitConversation(a, "session", id+"2")} {
		if got == other {
			t.Fatal("identity crossed scope")
		}
	}
	if exitConversation(a, "session", "") != "" {
		t.Fatal("invented session")
	}
}
