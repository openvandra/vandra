package codex

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestAccountRead(t *testing.T) {
	for _, tt := range []struct {
		name         string
		native       any
		label, email string
	}{
		{"signed out", nil, "", ""},
		{"api key", map[string]any{"type": "apiKey"}, "API key", ""},
		{"bedrock", map[string]any{"type": "amazonBedrock", "usesCodexManagedCredentials": true}, "Amazon Bedrock", ""},
		{"null email", map[string]any{"type": "chatgpt", "planType": "plus", "email": nil}, "ChatGPT Plus", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, s := newServer(t)
			s.account = tt.native
			account, _, err := a.Account(context.Background())
			if tt.native == nil && !errors.Is(err, app.ErrSignedOut) || tt.native != nil && err != nil {
				t.Fatal(err)
			}
			if tt.native == nil && account != nil || account.GetLabel() != tt.label || account.GetEmail() != tt.email {
				t.Fatalf("account %v", account)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if strings.Join(s.methods, ",") != "initialize,account/read" || len(s.accountParams) != 1 || len(s.accountParams[0]) != 0 {
				t.Fatalf("requests %v, params %v", s.methods, s.accountParams)
			}
		})
	}
}

func TestChatGPTPlans(t *testing.T) {
	for plan, want := range map[string]string{
		"free": "Free", "go": "Go", "plus": "Plus", "pro": "Pro", "prolite": "Pro Lite", "promax": "Pro Max", "team": "Team",
		"business": "Business", "self_serve_business_prolite": "Business", "self_serve_business_usage_based": "Business",
		"enterprise": "Enterprise", "ent26": "Enterprise", "enterprise_cbp_automation": "Enterprise", "enterprise_cbp_usage_based": "Enterprise",
		"edu": "Edu", "edu_plus": "Edu", "edu_pro": "Edu", "unknown": "", "future": "",
	} {
		t.Run(plan, func(t *testing.T) {
			a, s := newServer(t)
			s.account = map[string]any{"type": "chatgpt", "planType": plan, "email": "gardener@example.invalid"}
			account, _, err := a.Account(context.Background())
			label := "ChatGPT"
			if want != "" {
				label += " " + want
			}
			if err != nil || account.GetLabel() != label || account.GetEmail() != "gardener@example.invalid" {
				t.Fatalf("account %v, error %v", account, err)
			}
		})
	}
}

func TestSessionsRefreshAccount(t *testing.T) {
	a, s := newServer(t)
	r := &recorder{}
	ref := app.SessionRef{ID: "s", Cwd: "/w"}
	for _, plan := range []string{"plus", "pro"} {
		s.mu.Lock()
		s.account = map[string]any{"type": "chatgpt", "planType": plan, "email": "gardener@example.invalid"}
		s.mu.Unlock()
		if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hi"}, r); err != nil {
			t.Fatal(err)
		}
		ref.Native = r.bound[len(r.bound)-1]
		// A new connection resumes the session and reads the account again.
		a.Close()
	}
	if len(r.accounts) != 2 || r.accounts[0].GetLabel() != "ChatGPT Plus" || r.accounts[1].GetLabel() != "ChatGPT Pro" {
		t.Fatalf("reports %v", r.accounts)
	}
}

func TestAccountReadFailureDoesNotPreventTurn(t *testing.T) {
	a, s := newServer(t)
	s.accountError = &rpcError{Code: -1, Message: "unavailable"}
	if _, _, err := a.Account(context.Background()); err == nil {
		t.Fatal("probe hid read failure")
	}
	r := &recorder{}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "s", Cwd: "/w"}, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.accounts) != 0 {
		t.Fatalf("failed read reported %v", r.accounts)
	}
}

func TestAccountOutputFailureStopsSession(t *testing.T) {
	a, s := newServer(t)
	failure := errors.New("store unavailable")
	r := &recorder{failAccount: failure}
	err := a.Turn(ctx(t), app.SessionRef{ID: "s", Cwd: "/w"}, app.Prompt{Text: "hi"}, r)
	if !errors.Is(err, failure) {
		t.Fatalf("error %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, method := range s.methods {
		if method == "turn/start" {
			t.Fatal("started turn after output failure")
		}
	}
}
