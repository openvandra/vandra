package claude

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// signInRecheck is how long Claude Code's own configuration counts as
// signed out after a turn found it so, though it reports an account: one
// whose sign-in has lapsed.
const signInRecheck = 30 * time.Minute

type nativeAccount struct {
	Email            string `json:"email"`
	SubscriptionType string `json:"subscriptionType"`
	TokenSource      string `json:"tokenSource"`
	APIKeySource     string `json:"apiKeySource"`
	APIProvider      string `json:"apiProvider"`
}

func (a *Agent) Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	r, err := a.probe(ctx)
	if err != nil {
		return nil, nil, err
	}
	if r.signedOut || time.Since(time.Unix(0, a.loginFailed.Load())) < signInRecheck {
		return nil, nil, app.ErrSignedOut
	}
	return r.account, nil, nil
}

// signedOut is an initialize response whose account has no credential at all.
func signedOut(init json.RawMessage) bool {
	var r struct {
		Account *nativeAccount `json:"account"`
	}
	if json.Unmarshal(init, &r) != nil || r.Account == nil {
		return false
	}
	n := r.Account
	return (n.TokenSource == "" || n.TokenSource == "none") && n.APIKeySource == "" &&
		n.SubscriptionType == "" && (n.APIProvider == "" || n.APIProvider == "firstParty")
}

func account(n *nativeAccount) *apppb.AgentAccount {
	if n == nil {
		return nil
	}
	token := strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(n.TokenSource))
	var label string
	switch {
	case n.APIProvider == "bedrock":
		label = "Amazon Bedrock"
	case n.APIProvider == "vertex":
		label = "Google Vertex AI"
	case n.SubscriptionType != "":
		r, size := utf8.DecodeRuneInString(n.SubscriptionType)
		label = "Claude " + string(unicode.ToUpper(r)) + n.SubscriptionType[size:]
	case n.APIKeySource != "" || strings.Contains(token, "apikey"):
		label = "API key"
	}
	return &apppb.AgentAccount{Label: label, Email: n.Email}
}

// signInError is a turn Claude Code refused for want of signing in.
type signInError struct{ err error }

func (e signInError) Error() string   { return e.err.Error() }
func (e signInError) Unwrap() []error { return []error{e.err, app.ErrSignedOut} }

// needsSignIn says whether err is a turn Claude Code ended asking to be
// signed in: "Not logged in · Please run /login" and the like.
func needsSignIn(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "claude: turn failed") && strings.Contains(err.Error(), "/login")
}
