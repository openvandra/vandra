package claude

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestAccountFromInitialize(t *testing.T) {
	for _, tt := range []struct {
		name      string
		native    *nativeAccount
		label     string
		signedOut bool
	}{
		{"missing", nil, "", false},
		{"bedrock", &nativeAccount{APIProvider: "bedrock", SubscriptionType: "max"}, "Amazon Bedrock", false},
		{"vertex", &nativeAccount{APIProvider: "vertex", SubscriptionType: "pro"}, "Google Vertex AI", false},
		{"max", &nativeAccount{SubscriptionType: "max", APIKeySource: "env"}, "Claude Max", false},
		{"pro", &nativeAccount{SubscriptionType: "pro"}, "Claude Pro", false},
		{"team", &nativeAccount{SubscriptionType: "team"}, "Claude Team", false},
		{"enterprise", &nativeAccount{SubscriptionType: "enterprise"}, "Claude Enterprise", false},
		{"other", &nativeAccount{SubscriptionType: "future"}, "Claude Future", false},
		{"api key source", &nativeAccount{APIKeySource: "ANTHROPIC_API_KEY"}, "API key", false},
		{"api key token", &nativeAccount{TokenSource: "api_key"}, "API key", false},
		{"apiKey token", &nativeAccount{TokenSource: "apiKeyHelper"}, "API key", false},
		{"login token", &nativeAccount{TokenSource: "oauth"}, "", false},
		{"auth token", &nativeAccount{TokenSource: "ANTHROPIC_AUTH_TOKEN", APIProvider: "firstParty"}, "", false},
		{"signed out", &nativeAccount{TokenSource: "none", APIProvider: "firstParty"}, "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			trace := filepath.Join(t.TempDir(), "trace")
			t.Setenv("VANDRA_FAKE_ACCOUNT_TRACE", trace)
			var want *apppb.AgentAccount
			if tt.native != nil {
				tt.native.Email = "gardener@example.invalid"
				want = &apppb.AgentAccount{Label: tt.label, Email: tt.native.Email}
			}
			b, _ := json.Marshal(tt.native)
			t.Setenv("VANDRA_FAKE_ACCOUNT", string(b))
			got, _, err := h.agent.Account(ctx(t))
			if tt.signedOut {
				if !errors.Is(err, app.ErrSignedOut) {
					t.Fatalf("signed-out probe account %v, error %v", got, err)
				}
			} else if err != nil || !proto.Equal(got, want) {
				t.Fatalf("probe account %v, error %v; want %v", got, err, want)
			}
			events, err := os.ReadFile(trace)
			if err != nil || string(events) != "initialize\nexit\n" {
				t.Fatalf("probe lifecycle %q, error %v", events, err)
			}
			// Catalog discovery reuses the closed probe, without a turn.
			if _, err := h.agent.Commands(ctx(t)); err != nil {
				t.Fatal(err)
			}
			if lines := h.logLines(); len(lines) != 1 || !strings.Contains(lines[0], "--no-session-persistence") {
				t.Fatalf("launches %q", lines)
			}
			entries, err := os.ReadDir(h.agent.Projects)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				files, err := os.ReadDir(h.agent.Projects + "/" + entry.Name())
				if err != nil || len(files) != 0 {
					t.Fatalf("probe wrote transcript: %v, %v", files, err)
				}
			}
			if _, err := h.turn(ctx(t), "hello"); err != nil {
				t.Fatal(err)
			}
			// One not signed in has no account to report.
			if tt.signedOut && len(h.accounts) != 0 || !tt.signedOut && (len(h.accounts) != 1 || !proto.Equal(h.accounts[0], want)) {
				t.Fatalf("session accounts %v", h.accounts)
			}
		})
	}
}

func TestProviderSessionDoesNotReportItsAccountAsOwn(t *testing.T) {
	h := newHarness(t)
	t.Setenv("VANDRA_FAKE_ACCOUNT", `{"subscriptionType":"max","email":"gardener@example.invalid"}`)
	h.ref.Provider = &app.Provider{Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT}
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	if len(h.accounts) != 0 {
		t.Fatalf("provider account reported as own: %v", h.accounts)
	}
}

func TestNewSessionRefreshesAccountWithoutOlderProcessOverwritingIt(t *testing.T) {
	h := newHarness(t)
	t.Setenv("VANDRA_FAKE_ACCOUNT", `{"subscriptionType":"pro"}`)
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	original := h.ref
	h.ref.ID = "accountaaaaaaaaaaaaaaaaaaa"
	t.Setenv("VANDRA_FAKE_ACCOUNT", `{"subscriptionType":"max"}`)
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.ref = original
	// Revisit the first process with its original launch environment.
	t.Setenv("VANDRA_FAKE_ACCOUNT", `{"subscriptionType":"pro"}`)
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	if len(h.accounts) != 2 || h.accounts[0].GetLabel() != "Claude Pro" || h.accounts[1].GetLabel() != "Claude Max" {
		t.Fatalf("session reports %v", h.accounts)
	}
}

// Claude Code not signed in reports no account for its turns to make the
// agent ready; a turn it refuses for want of signing in says the agent is
// signed out, and so does its account for a while after, unless the turn
// ran through a provider.
func TestATurnNotSignedInSaysSo(t *testing.T) {
	h := newHarness(t)
	t.Setenv("VANDRA_FAKE_ACCOUNT", `{"tokenSource":"none","apiProvider":"firstParty"}`)
	_, err := h.turn(ctx(t), "fail")
	if !errors.Is(err, app.ErrSignedOut) || !strings.Contains(err.Error(), "Please run /login") {
		t.Fatalf("turn: %v", err)
	}
	if len(h.accounts) != 0 {
		t.Fatalf("reported %v", h.accounts)
	}
	if _, _, err := h.agent.Account(ctx(t)); !errors.Is(err, app.ErrSignedOut) {
		t.Fatalf("account: %v", err)
	}

	through := newHarness(t)
	through.ref.Provider = &app.Provider{Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT}
	if _, err := through.turn(ctx(t), "fail"); err == nil || errors.Is(err, app.ErrSignedOut) {
		t.Fatalf("through a provider: %v", err)
	}
}

// One whose sign-in lapsed reports an account; it counts as signed out
// once a turn finds it so.
func TestALapsedSignInCountsAsSignedOut(t *testing.T) {
	h := newHarness(t)
	t.Setenv("VANDRA_FAKE_ACCOUNT", `{"subscriptionType":"max","email":"gardener@example.invalid"}`)
	if _, _, err := h.agent.Account(ctx(t)); err != nil {
		t.Fatalf("before: %v", err)
	}
	if _, err := h.turn(ctx(t), "fail"); !errors.Is(err, app.ErrSignedOut) {
		t.Fatalf("turn: %v", err)
	}
	if _, _, err := h.agent.Account(ctx(t)); !errors.Is(err, app.ErrSignedOut) {
		t.Fatalf("after: %v", err)
	}
}

// Claude Code answering initialize late, as it does while it asks its
// servers over a stalled network, still starts.
func TestASlowInitializeStarts(t *testing.T) {
	h := newHarness(t)
	defer func(was time.Duration) { controlTimeout = was }(controlTimeout)
	controlTimeout = 100 * time.Millisecond
	t.Setenv("VANDRA_FAKE_INIT_DELAY", "500ms")
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
}
