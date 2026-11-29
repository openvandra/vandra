package codex

import (
	"slices"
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
