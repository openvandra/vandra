package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

// providerPrefix marks the providers Vandra defines for a thread, which
// Codex's own settings do not have.
const providerPrefix = "vandra-"

func isVandraProvider(provider string) bool {
	return strings.HasPrefix(provider, providerPrefix)
}

// ProviderDialects says Codex can use endpoints of the Responses API, the
// only wire API it has.
func (*Agent) ProviderDialects() []string { return []string{"openai.responses"} }

// ClaudeAccount: Codex cannot run on one.
func (*Agent) ClaudeAccount() bool { return false }

// providerID is the id Codex knows p by, one for each URL and key file a
// save gives it, so that a thread defined with those a save replaced is
// not used again; empty for its own.
func providerID(p *app.Provider) string {
	if p == nil {
		return ""
	}
	h := sha256.Sum256([]byte(p.BaseURL + "\x00" + p.SecretFile))
	return providerPrefix + p.ID + "-" + hex.EncodeToString(h[:4])
}

// throughOf is the id of the Vandra provider a thread run with provider
// went through, as providerID made it; empty for one of Codex's own.
func throughOf(provider string) string {
	rest, ok := strings.CutPrefix(provider, providerPrefix)
	if !ok {
		return ""
	}
	id, sum, ok := strings.Cut(rest, "-")
	if _, err := hex.DecodeString(sum); !ok || err != nil || len(sum) != 8 {
		return ""
	}
	return id
}

// fits says whether a thread running with provider got matches want. When
// want is empty (a fresh thread started on Codex's own settings), any
// non-Vandra provider fits; otherwise got must match want exactly.
func fits(got, want string) bool {
	if want == "" {
		return !strings.HasPrefix(got, providerPrefix)
	}
	return got != "" && got == want
}

// withProvider has a thread started or resumed with params run with p,
// defined for that thread alone. Codex reads the key by running a command
// on its file, so that it is in neither arguments nor environment.
func withProvider(params map[string]any, p *app.Provider) {
	if p == nil {
		return
	}
	id := providerID(p)
	params["modelProvider"] = id
	if p.ContextWindow > 0 {
		params["config"].(map[string]any)["model_context_window"] = p.ContextWindow
	}
	params["config"].(map[string]any)["model_providers"] = map[string]any{id: map[string]any{
		"name":     p.Name,
		"base_url": p.BaseURL,
		"wire_api": "responses",
		"auth":     map[string]any{"command": "/bin/cat", "args": []string{p.SecretFile}},
	}}
}

// Resume goes on with a thread in Codex's own interface.
func (*Agent) Resume() string { return "codex resume {id}" }

func (*Agent) Forks() {}

func (*Agent) PrepareRewind(app.SessionRef) error { return nil }

// Interleaves: Codex takes a message's images among its text.
func (*Agent) Interleaves() bool { return true }

// needsProviderHandoff reports whether err is Codex rejecting thread/resume
// solely because the saved thread is pinned to a different model provider than
// requested, returning that previous provider id when matched. Unrelated
// -32600 errors and same-provider failures return ("", false).
func needsProviderHandoff(err error, requested string) (string, bool) {
	var rpc *rpcError
	if !errors.As(err, &rpc) || rpc.Code != -32600 || requested == "" {
		return "", false
	}
	if len(rpc.Data) != 0 {
		var data struct {
			Type          string `json:"type"`
			ModelProvider string `json:"modelProvider"`
		}
		if json.Unmarshal(rpc.Data, &data) == nil && data.Type != "" {
			if data.Type == "modelProviderNotConfigured" {
				if strings.HasPrefix(data.ModelProvider, providerPrefix) && data.ModelProvider != requested {
					return data.ModelProvider, true
				}
				return "", false
			}
			// Structured error of another kind: never infer a provider switch from prose.
			return "", false
		}
	}
	msg := strings.TrimPrefix(rpc.Message, "failed to load configuration: ")
	rest, ok := strings.CutPrefix(msg, "Cannot change this thread's model provider from `")
	if !ok {
		return "", false
	}
	rest, ok = strings.CutSuffix(rest, "` on resume.")
	if !ok {
		return "", false
	}
	from, to, ok := strings.Cut(rest, "` to `")
	if !ok || from == "" || strings.Contains(from, "`") || to != requested || from == to {
		return "", false
	}
	return from, true
}

// isRPCRejection reports whether app-server explicitly rejected a request via
// JSON-RPC error (proving the request did not start), as opposed to a
// transport drop or deadline where execution is uncertain.
func isRPCRejection(err error) bool {
	var rpc *rpcError
	return errors.As(err, &rpc)
}

// isThreadNotFound reports whether app-server explicitly reported that the
// target threadID does not exist (safe to treat as inactive during handoff),
// matching Codex's exact error formats and target threadID without swallowing
// unrelated -32600 or -32602 errors or errors naming a different thread.
func isThreadNotFound(err error, threadID string) bool {
	var rpc *rpcError
	if !errors.As(err, &rpc) || rpc.Code != -32600 || threadID == "" || len(rpc.Data) != 0 {
		return false
	}
	return rpc.Message == "thread not found: "+threadID ||
		rpc.Message == "no rollout found for thread id "+threadID
}
