package codex

import (
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
)

// Codex may keep a loaded thread's provider through any resume; the session
// then goes on in a fork of it that runs with its own.
func TestAThreadHeldWithAnotherProviderGoesOnInAFork(t *testing.T) {
	a, s := newServer(t)
	s.held = "vandra-gone"
	bound := session
	bound.Native = "thr-old"
	r := &recorder{}
	if err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	fork := s.threads[len(s.threads)-1]
	if !slices.Equal(r.bound, []string{"fork-of-thr-old"}) || fork["threadId"] != "thr-old" || fork["modelProvider"] != "openai" {
		t.Fatalf("bound %v, fork %v", r.bound, fork)
	}
	if got := s.turns[0]["threadId"]; got != "fork-of-thr-old" {
		t.Fatalf("turn ran on %v", got)
	}
}

// An active thread on a provider from Codex's settings may belong to
// another client, even when this session requests a Vandra provider.
func TestActiveThreadOnAnotherClientsProviderIsNotInterrupted(t *testing.T) {
	a, s := newServer(t)
	s.held = "openai"
	s.active = "turn-owned-elsewhere"
	bound := session
	bound.Native = "thr-old"
	bound.Provider = &app.Provider{ID: "test", BaseURL: "https://example.invalid", SecretFile: "/synthetic/key"}
	err := a.Turn(ctx(t), bound, app.Prompt{Text: "hi"}, &recorder{})
	if err == nil || !strings.Contains(err.Error(), "another client may have it open") {
		t.Fatalf("got %v", err)
	}
	for _, method := range methodsAfter(s, 0) {
		if method == "turn/interrupt" || method == "thread/fork" || method == "turn/start" {
			t.Fatalf("sent %s to another client's thread", method)
		}
	}
}
