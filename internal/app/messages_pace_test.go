package app

import (
	"context"
	"errors"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"golang.org/x/time/rate"
)

// A session past its pace waits for its turn rather than being refused,
// and one whose pace has recovered is forgotten.
func TestSendingPastThePaceWaits(t *testing.T) {
	a := newFixture(t).app
	for range sendBurst {
		if err := a.paceSend(t.Context(), sidA); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), sendEvery/4)
	defer cancel()
	var refused *state.Rejection
	if err := a.paceSend(ctx, sidA); err == nil || errors.As(err, &refused) {
		t.Fatalf("a send past the pace went at once or was refused: %v", err)
	}
	a.mu.Lock()
	a.sends["idle"] = rate.NewLimiter(rate.Every(sendEvery), sendBurst)
	a.mu.Unlock()
	if err := a.paceSend(t.Context(), sidB); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	_, idle := a.sends["idle"]
	_, spent := a.sends[sidA]
	a.mu.Unlock()
	if idle || !spent {
		t.Fatalf("kept the recovered pace %v, forgot the spent one %v", idle, !spent)
	}
}
