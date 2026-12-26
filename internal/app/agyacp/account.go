package agyacp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

// maxSettings bounds agy's settings file read.
const maxSettings = 1 << 20

// Kind is how agy signs in, as far as Vandra can tell without reading its
// credentials.
type Kind int

const (
	// KindUnknown is a configuration Vandra does not recognize.
	KindUnknown Kind = iota
	// KindGoogle is a personal Google account ("oauth-personal").
	KindGoogle
	// KindEnterprise is Gemini Enterprise ("oauth-business").
	KindEnterprise
	// KindAPIKey is a Gemini API key ("gemini-api-key").
	KindAPIKey
	// KindPlatform is Gemini Enterprise Agent Platform, formerly Vertex
	// AI ("agent-platform").
	KindPlatform
)

// Tier is the subscription agy says a session runs on, in session/new's
// _meta.antigravity.tier.
type Tier struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// settings are what Vandra reads of agy's settings file: never a key or
// a token.
type settings struct {
	ModelProvider string          `json:"modelProvider"`
	GCP           json.RawMessage `json:"gcp"`
}

// classify tells how agy signs in from its settings, whether the API key
// it would use is set, and the tier it last said.
//
// A Gemini API key is used only with modelProvider "gemini" and the key
// in the environment; a Google Cloud project is a "gcp" setting. Without
// either agy signs in with a Google account, personal unless its tier
// says Enterprise. Settings it cannot read, or a provider it does not
// know, are unknown.
func classify(s settings, readable, keySet bool, tier Tier) Kind {
	if !readable {
		return KindUnknown
	}
	switch s.ModelProvider {
	case "gemini":
		if keySet {
			return KindAPIKey
		}
		return KindUnknown
	case "":
	default:
		return KindUnknown
	}
	if len(s.GCP) > 0 && string(s.GCP) != "null" {
		return KindPlatform
	}
	// agy says no more of an account than its tier, so Enterprise is told
	// by the tier's id or name alone; one not named so counts as personal,
	// the more restricted. Before a session has said its tier, a Google
	// sign-in counts as personal too.
	t := strings.ToLower(tier.ID + " " + tier.Name)
	if strings.Contains(t, "enterprise") || strings.Contains(t, "business") {
		return KindEnterprise
	}
	return KindGoogle
}

// SignsInWithKey says agy, with its settings directory home and the
// environment env, signs in with a Gemini API key; home empty is its
// usual one.
func SignsInWithKey(home string, env []string) bool {
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		home = filepath.Join(h, ".gemini", "antigravity-cli")
	}
	s, readable := readSettings(filepath.Join(home, "settings.json"))
	return classify(s, readable, hasKey(env), Tier{}) == KindAPIKey
}

// readSettings reads agy's settings file; a missing one is its defaults.
func readSettings(path string) (settings, bool) {
	var s settings
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, true
	}
	if err != nil {
		return s, false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxSettings+1))
	if err != nil || len(b) > maxSettings {
		return s, false
	}
	// Some editors save it with a byte order mark, which agy takes.
	b = []byte(strings.TrimPrefix(string(b), "\uFEFF"))
	if len(strings.TrimSpace(string(b))) == 0 {
		return s, true
	}
	return s, json.Unmarshal(b, &s) == nil
}

// account is the account kind as a person would name it.
func account(k Kind, tier Tier, email string) *apppb.AgentAccount {
	switch k {
	case KindGoogle:
		label := "Google account"
		if tier.Name != "" {
			label = tier.Name
		}
		return &apppb.AgentAccount{Label: label, Email: email}
	case KindEnterprise:
		return &apppb.AgentAccount{Label: "Gemini Enterprise", Email: email}
	case KindAPIKey:
		return &apppb.AgentAccount{Label: "Gemini API key"}
	case KindPlatform:
		return &apppb.AgentAccount{Label: "Gemini Enterprise Agent Platform"}
	}
	return &apppb.AgentAccount{Label: "Unknown sign-in"}
}

// Restrictions are the uses agy permits signed in as k. Signed in with a
// personal Google account permits personal, agent and scheduled turns,
// but neither model proxying nor use by a share's guest.
// An API key, Enterprise and Agent Platform permit every use. A
// sign-in Vandra cannot tell permits none.
func Restrictions(k Kind) *apppb.AgentRestrictions {
	switch k {
	case KindGoogle:
		return &apppb.AgentRestrictions{
			Restricted: true,
			Allowed: []apppb.AgentUse{
				apppb.AgentUse_AGENT_USE_PERSON,
				apppb.AgentUse_AGENT_USE_AGENT,
				apppb.AgentUse_AGENT_USE_SCHEDULED,
			},
			Reason: "Personal entitlements cannot serve as a model proxy or be shared with guests.",
		}
	case KindEnterprise, KindAPIKey, KindPlatform:
		return nil
	}
	return &apppb.AgentRestrictions{
		Restricted: true,
		Reason:     "Vandra cannot tell how Antigravity signs in, so it runs no sessions with it.",
	}
}

// parseStatusOutput extracts the signed-in email from `agy login --status`
// standard output (e.g. "Signed in as <email> (Google OAuth)." or
// "Signed in as <email>.").
func parseStatusOutput(stdout []byte) (email string, signedIn bool) {
	for _, raw := range strings.Split(string(stdout), "\n") {
		line := strings.TrimSpace(raw)
		rest, ok := strings.CutPrefix(line, "Signed in as ")
		if !ok {
			continue
		}
		if fields := strings.Fields(rest); len(fields) > 0 {
			cand := strings.TrimRight(fields[0], ".,;:)")
			if validEmail(cand) {
				return cand, true
			}
		}
		return "", true
	}
	return "", false
}

func validEmail(s string) bool {
	if s == "" || len(s) > 256 || !strings.Contains(s, "@") {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// classifyTurnError wraps agy's authentication failure (-32000 Authentication
// required) as ErrOAuthExpired, adding ErrSignedOut only for the default
// login so an added account expiry never marks the default login signed out.
func classifyTurnError(accountID string, err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *acp.RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32000 {
		return err
	}
	msg := strings.ToLower(rpcErr.Message)
	if !strings.Contains(msg, "authentication required") && !strings.Contains(msg, "not signed in") && !strings.Contains(msg, "unauthenticated") {
		return err
	}
	if accountID == "" {
		return fmt.Errorf("%w: %w", errors.Join(app.ErrOAuthExpired, app.ErrSignedOut), err)
	}
	return fmt.Errorf("%w: %w", app.ErrOAuthExpired, err)
}
