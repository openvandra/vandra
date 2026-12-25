package claude

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// Words given to a running turn reach Claude Code as the user's, the turn
// goes on to answer them, and the transcript shows them as a steer. With
// no turn running, none are taken.
func TestSteeringGivesTheRunningTurnMoreWords(t *testing.T) {
	h := newHarness(t)
	if err := h.agent.Steer(ctx(t), h.ref, app.Prompt{Text: "early"}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("steering no turn: %v", err)
	}
	done := make(chan error, 1)
	var got []string
	go func() {
		var err error
		got, err = h.turn(ctx(t), "steerable")
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !h.logged("steerable")() {
		if time.Now().After(deadline) {
			t.Fatal("the turn did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for {
		err := h.agent.Steer(ctx(t), h.ref, app.Prompt{Text: "and more"})
		if err == nil {
			break
		}
		if !errors.Is(err, app.ErrNoTurn) || time.Now().After(deadline) {
			t.Fatalf("steering: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(got, func(g string) bool { return strings.HasSuffix(g, "=agent:heard and more") }) {
		t.Fatalf("turn showed %q", got)
	}
	// Shown as soon as it is given, under the id the transcript names it by.
	shown := slices.IndexFunc(got, func(g string) bool { return strings.HasSuffix(g, "=user:and more(steer)") })
	if shown < 0 || shown > slices.IndexFunc(got, func(g string) bool { return strings.HasSuffix(g, "=agent:heard and more") }) {
		t.Fatalf("turn showed %q", got)
	}
	id, _, _ := strings.Cut(got[shown], "=")
	if tr := h.transcript(); !slices.Contains(tr, "user:and more(steer)") || !slices.Contains(h.userIDs(), id) {
		t.Fatalf("transcript %q, user ids %q, shown as %q", tr, h.userIDs(), id)
	}
	if err := h.agent.Steer(ctx(t), h.ref, app.Prompt{Text: "late"}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("steering an ended turn: %v", err)
	}
}
