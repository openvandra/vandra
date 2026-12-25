package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestOAuthTurnDenials(t *testing.T) {
	for _, tc := range []struct {
		result   string
		failures string
		want     error
	}{
		{"API Error: 401 OAuth token has expired. Please run /login", "", app.ErrOAuthExpired},
		{"", `["API Error: 401 OAuth token revoked."]`, app.ErrOAuthRevoked},
		{"API Error: 401 Unauthorized", "", nil},
		{"command failed: API Error: 401 OAuth token revoked", "", nil},
		{"API Error: 401 previous error: OAuth token expired", "", nil},
		{"API Error: 401 OAuth token expired yesterday according to logs", "", nil},
		{`API Error: 401 {"error":{"type":"invalid_request_error","message":"OAuth token revoked"}}`, "", nil},
		{"", `["execution failed","API Error: 401 OAuth token revoked"]`, nil},
	} {
		got := oauthDenial(frame{Result: tc.result, Errors: json.RawMessage(tc.failures)})
		if got != tc.want {
			t.Errorf("result %q errors %q: got %v, want %v", tc.result, tc.failures, got, tc.want)
		}
	}
}

func TestOAuthDenialIsSanitizedAcrossTurnPaths(t *testing.T) {
	t.Run("home with login prompt", func(t *testing.T) {
		h := newHarness(t)
		_, err := h.turn(ctx(t), "denial")
		if !errors.Is(err, app.ErrOAuthRevoked) || !errors.Is(err, app.ErrSignedOut) || err.Error() != "OAuth token revoked. Please run /login" {
			t.Error("home denial lost its sign-in prompt or exposed the original error")
		}
	})
	t.Run("reattached account", func(t *testing.T) {
		h := heldHarness(t)
		h.ref.Provider = secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, "synthetic")
		h.detachDuring("tool-denial", h.askedYet)
		h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
		if err := h.nextNode().Reattach(ctx(t), h.ref, &recorder{h: h}); err != app.ErrOAuthRevoked {
			t.Error("reattached denial did not return the fixed OAuth error")
		}
	})
	t.Run("woken account", func(t *testing.T) {
		h := newHarness(t)
		h.ref.Provider = secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, "synthetic")
		woke := wokeOf(h)
		if _, err := h.turn(ctx(t), "wake-denial"); err != nil {
			t.Fatal(err)
		}
		awaitWoke(t, woke)
		if err := h.agent.FollowWoken(ctx(t), h.ref, &recorder{h: h}); err != app.ErrOAuthRevoked {
			t.Error("woken denial did not return the fixed OAuth error")
		}
	})
}

func TestOAuthDenialDuringInterruptGrace(t *testing.T) {
	h := newHarness(t)
	h.ref.Provider = secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, "synthetic")
	c, cancel := context.WithCancel(ctx(t))
	defer cancel()
	err := h.agent.Turn(c, h.ref, app.Prompt{Text: "interrupt-denial"}, &recorder{h: h, live: func(app.Live) { cancel() }})
	if err != app.ErrOAuthRevoked {
		t.Error("interrupt discarded or exposed the account denial")
	}
}

func TestHomeOAuthPromptBeyondDisplayLimit(t *testing.T) {
	frames := make(chan frame, 1)
	frames <- frame{Type: "result", Subtype: "success", IsError: true,
		Result: "API Error: 401 OAuth token expired. " + strings.Repeat("x", maxError) + " Please run /login"}
	tr := newTurn(t.Context(), new(process), &recorder{h: new(harness)}, "", "")
	err := new(Agent).follow(tr, app.SessionRef{}, frames)
	if !errors.Is(err, app.ErrOAuthExpired) || !errors.Is(err, app.ErrSignedOut) || err.Error() != "OAuth token expired. Please run /login" {
		t.Error("lost the sign-in instruction or exposed the original failure")
	}
}
