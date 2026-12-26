package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
)

// ClearAgentEnv has already removed the token from the process. Bind only
// to the native sign-in actually passed to the standalone Claude plugin.
func setupTokenDigest(env []string) string {
	for _, entry := range env {
		if token, ok := strings.CutPrefix(entry, "CLAUDE_CODE_OAUTH_TOKEN="); ok && strings.TrimSpace(token) != "" {
			sum := sha256.Sum256([]byte(entry))
			return hex.EncodeToString(sum[:])
		}
	}
	return ""
}

func (e *exitEngines) homeDigest(id string, account *apppb.AgentAccount) string {
	digest := exit.AccountDigest(account)
	if e.nodeHosted || id != "claude" || account.GetEmail() != "" {
		return digest
	}
	// A plan label alone can be shared by different logins. Keep plan
	// changes distinct even when the native token stays the same.
	if e.claudeTokenHash == "" {
		return ""
	}
	return "oauth:" + e.claudeTokenHash + ":" + digest
}

func (e *exitEngines) refreshAccount(id string, account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions, err error) {
	// Serialize account invalidation with bridge reports and plan reads.
	e.mu.Lock()
	defer e.mu.Unlock()
	row := exitAgentStatus{Agent: id, State: "sign-in unknown"}
	switch {
	case errors.Is(err, app.ErrSignedOut):
		// A signed-out reading does not establish a different account.
		row.State = "signed out"
		row.Allowed = restrictions == nil || !restrictions.Restricted || slices.Contains(restrictions.Allowed, apppb.AgentUse_AGENT_USE_BRIDGE)
	case err == nil:
		row.State = account.GetLabel()
		if row.State == "" {
			row.State = "signed in"
		}
		row.Allowed = restrictions == nil || !restrictions.Restricted || slices.Contains(restrictions.Allowed, apppb.AgentUse_AGENT_USE_BRIDGE)
		row.Own = true
		row.account = e.homeDigest(id, account)
		// Never read or merge a previous login's windows if invalidation failed.
		if !e.windows.SignedIn(id, row.account) && !e.nodeHosted {
			row.account = ""
		}
	}
	row.NoModels = row.Own && len(e.models[id]) == 0
	e.states[id] = row
}
