package claude

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// ProviderDialects says Claude Code can use Messages API endpoints.
func (*Agent) ProviderDialects() []string { return []string{"anthropic.messages"} }

// ClaudeAccount says it can use subscription accounts signed in with
// `claude setup-token`.
func (*Agent) ClaudeAccount() bool { return true }

// authVars choose where Claude Code's requests go and how they sign in.
// With a provider none comes from the Node's environment or the user's
// settings: each would win over the provider's.
var authVars = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
}

// quietVars keep a Claude Code whose requests are bridged from sending
// anything else from this Node itself: telemetry, error reports, update
// checks and the like, which would show its address.
var quietVars = []string{
	"DISABLE_TELEMETRY=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	// OpenTelemetry is an independent opt-in, even with nonessential traffic off.
	"CLAUDE_CODE_ENABLE_TELEMETRY=0",
}

// pickedVars have a bridged Claude Code send each of its own names for a
// model as picked: "opus" goes out as "opus", not the version this Node's
// Claude Code would take it for, so that the engine answering, which
// lists it, says which model it means. Its background requests, on
// "haiku", likewise.
var pickedVars = []string{
	"ANTHROPIC_DEFAULT_OPUS_MODEL=opus", "ANTHROPIC_DEFAULT_SONNET_MODEL=sonnet",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL=haiku", "ANTHROPIC_DEFAULT_FABLE_MODEL=fable",
}

// An account uses its own model names. A bridge sets its picks after
// clearing all the ways a parent or the user's settings could override them.
var modelVars = []string{
	"ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL",
	"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL",
}

// providerEnv is the environment for a process of s: env without what a
// parent Claude Code set, and with s's provider, without the Node's way to
// sign in. An account's token can only go in the environment.
func providerEnv(env []string, p *app.Provider) ([]string, error) {
	env, err := providerBaseEnv(env, p)
	if err != nil || p == nil {
		return env, err
	}
	return compactEnv(env, capacityEnv(p)), nil
}

// Build both the launch and holder environments from one credential read.
func providerBaseEnv(env []string, p *app.Provider) ([]string, error) {
	env = childEnv(env)
	if p == nil {
		return env, nil
	}
	env = slices.DeleteFunc(env, func(e string) bool {
		k, _, _ := strings.Cut(e, "=")
		k = strings.ToUpper(k)
		if (p.Bridged || p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT) && slices.Contains(modelVars, k) {
			return true
		}
		return slices.Contains(authVars, k)
	})
	if p.Bridged {
		for _, q := range quietVars {
			k, _, _ := strings.Cut(q, "=")
			env = slices.DeleteFunc(env, func(e string) bool { key, _, _ := strings.Cut(e, "="); return strings.EqualFold(key, k) })
		}
		env = slices.Concat(env, quietVars, pickedVars)
	}
	if p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
		token, err := os.ReadFile(p.SecretFile)
		if err != nil {
			return nil, fmt.Errorf("claude: reading the provider's token: %w", err)
		}
		env = append(env, "CLAUDE_CODE_OAUTH_TOKEN="+string(token))
	}
	return env, nil
}

// A provider declares capacity, never a user compaction preference.
// Claude Code ignores MAX_CONTEXT_TOKENS for recognized models. Disable
// the 1M extension for small providers even when using a known alias.
func capacityEnv(p *app.Provider) map[string]string {
	if p.ContextWindow <= 0 {
		return nil
	}
	env := map[string]string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS": strconv.FormatInt(p.ContextWindow, 10)}
	if p.ContextWindow <= 200_000 {
		env["CLAUDE_CODE_DISABLE_1M_CONTEXT"] = "1"
	}
	return env
}

func memoryEnv(env []string, memory string) []string {
	if memory == "" || memory == "default" {
		return env
	}
	const key = "CLAUDE_CODE_DISABLE_AUTO_MEMORY="
	env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, key) })
	if memory == "off" {
		env = append(env, key+"1")
	}
	return env
}

// sessionSettings are the settings that point a process at p, above the
// user's own: an endpoint's URL, and its key read by a command on its file
// so that the key is in neither arguments nor environment.
func sessionSettings(p *app.Provider, memory string, fallback map[string]string) ([]string, error) {
	settings := providerSettings(p)
	if fallback != nil {
		if fallback["DISABLE_AUTO_COMPACT"] == "1" {
			settings["autoCompactEnabled"] = false
			settings["idleCompaction"] = false
		}
		if p == nil {
			settings["env"] = fallback
		} else {
			maps.Copy(settings["env"].(map[string]string), fallback)
		}
	}
	switch memory {
	case "", "default":
		if len(settings) == 0 {
			return nil, nil
		}
	case "on", "off":
		settings["autoMemoryEnabled"] = memory == "on"
	default:
		return nil, fmt.Errorf("claude: invalid claude_auto_memory %q", memory)
	}
	b, _ := json.Marshal(settings)
	return []string{"--settings", string(b)}, nil
}

// providerSettings are the settings sessionSettings gives, none for nil.
func providerSettings(p *app.Provider) map[string]any {
	if p == nil {
		return map[string]any{}
	}
	env := map[string]string{}
	maps.Copy(env, capacityEnv(p))
	for _, k := range authVars {
		env[k] = ""
	}
	if p.Bridged || p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
		for _, k := range modelVars {
			env[k] = ""
		}
	}
	if p.Bridged {
		// Above the user's own settings, which may turn them back on or
		// name a model for an alias.
		for _, q := range slices.Concat(quietVars, pickedVars) {
			k, v, _ := strings.Cut(q, "=")
			env[k] = v
		}
	}
	settings := map[string]any{"env": env}
	if p.Kind == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
		env["ANTHROPIC_BASE_URL"] = p.BaseURL
		settings["apiKeyHelper"] = printFile(p.SecretFile)
	} else {
		delete(env, "CLAUDE_CODE_OAUTH_TOKEN")
	}
	return settings
}

// providerKey says which provider a process runs with, where and with
// which key file, whether quieted for a bridge and sending its aliases as
// picked, and the context window it compacts within: a process whose URL
// or key file a save replaced, or started before it was bridged so, is
// not used again.
func providerKey(p *app.Provider) string {
	key := providerRoute(p)
	if p != nil && p.ContextWindow > 0 {
		return key + "/" + strconv.FormatInt(p.ContextWindow, 10)
	}
	return key
}

func providerRoute(p *app.Provider) string {
	if p == nil {
		return ""
	}
	key := p.ID + "\x00" + p.BaseURL + "\x00" + p.SecretFile
	if p.Bridged {
		key += "\x00quiet\x00picked"
	}
	return key
}

// providerOf is the provider a providerKey names, as this Node writes it
// or as an earlier one did, with no URL or key file.
func providerOf(key string) string {
	if i := strings.IndexAny(key, "\x00/"); i >= 0 {
		return key[:i]
	}
	return key
}

// Resume goes on with a session in Claude Code's own interface.
func (*Agent) Resume() string { return "claude --resume {id}" }

// Interleaves: Claude Code takes a message's images among its text.
func (*Agent) Interleaves() bool { return true }
