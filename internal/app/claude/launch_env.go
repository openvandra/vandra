package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

type launchEnvironment struct {
	idle             *process
	window           int64
	vars, base       []string
	settingsLogin    bool
	fallback         map[string]string
	digest, identity string
	err              error
}

// Read credentials and preferences outside the agent lock. Environment is
// for a safe restart. Identity alone decides who may receive another turn
// while the process still has work.
func environmentFor(s app.SessionRef) launchEnvironment {
	p := s.Provider
	base, err := providerBaseEnv(os.Environ(), p)
	if err != nil {
		return launchEnvironment{err: err}
	}
	settings := readUserSettings(base)
	var login []string
	if p == nil {
		present := func(raw json.RawMessage) bool {
			var value string
			return len(raw) != 0 && (json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) != "")
		}
		if present(settings.APIKeyHelper) {
			login = append(login, "apiKeyHelper="+string(settings.APIKeyHelper))
		}
		for key, value := range settings.Env {
			if loginKey(strings.ToUpper(key)) && present(value) {
				login = append(login, "settings."+key+"="+string(value))
			}
		}
	}
	identity, err := launchIdentity(p, base, login)
	if err != nil {
		return launchEnvironment{err: err}
	}
	env := slices.Clone(base)
	fallback := compactFallback(s)
	if p != nil && p.ContextWindow > 0 {
		env = compactEnv(env, capacityEnv(p))
		if fallback == nil {
			fallback = map[string]string{nativeWindow: unmanagedWindow(p.ContextWindow, base, settings, s.Cwd)}
		}
	}
	limit := fallback[nativeWindow]
	if fallback == nil && p != nil && p.Bridged {
		// Until the bridge reports capacity, remember how large this
		// process could run without overriding the user's native settings.
		limit = unmanagedWindow(defaultNativeWindow, base, settings, s.Cwd)
	}
	window, _ := strconv.ParseInt(limit, 10, 64)
	env = compactEnv(env, fallback)
	return launchEnvironment{
		window: window,
		vars:   env, base: base, fallback: fallback, digest: environmentDigest(env, false),
		identity: identity, settingsLogin: len(login) != 0,
	}
}

func loginKey(k string) bool {
	return settingsKeys[k] && !slices.Contains(modelVars, k) || k == "HOME" || k == "USERPROFILE" ||
		k == "CLAUDE_CONFIG_DIR" || k == "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR" ||
		k == "CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR" || k == "ANTHROPIC_CUSTOM_HEADERS" ||
		strings.HasPrefix(k, "ANTHROPIC_") && strings.HasSuffix(k, "_BASE_URL")
}

func launchIdentity(p *app.Provider, env, login []string) (string, error) {
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if loginKey(strings.ToUpper(key)) {
			login = append(login, entry)
		}
	}
	if p != nil {
		login = append(login, fmt.Sprintf("provider=%d:%s", p.Kind, providerRoute(p)))
		if p.Kind == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT && p.SecretFile != "" {
			key, err := os.ReadFile(p.SecretFile)
			if err != nil {
				return "", fmt.Errorf("claude: reading the provider's key: %w", err)
			}
			login = append(login, fmt.Sprintf("key=%x", sha256.Sum256(key)))
		}
	}
	return digestEntries(login), nil
}

// Ignore shell metadata that changes across restarts.
func environmentDigest(env []string, legacy bool) string {
	var relevant []string
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		if !legacy && (key == "DISABLE_AUTO_COMPACT" || key == "DISABLE_COMPACT" || key == "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE") ||
			settingsKeys[key] || strings.HasPrefix(key, "ANTHROPIC_") || strings.HasPrefix(key, "CLAUDE_CODE_") ||
			key == "CLAUDE_CONFIG_DIR" || key == "HOME" || key == "USERPROFILE" || key == "DISABLE_TELEMETRY" || key == "DISABLE_AUTOUPDATER" {
			relevant = append(relevant, entry)
		}
	}
	return digestEntries(relevant)
}

func digestEntries(entries []string) string {
	slices.Sort(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Old tags have only an aggregate. Verify the entire old record at its
// recorded capacity, even when the new Node has yet to learn it. Never
// guess missing environment values or accept a provider ID on its own.
func (l launchEnvironment) matches(p *process, provider *app.Provider) bool {
	if l.err != nil || providerOf(p.provider) != providerOf(providerKey(provider)) {
		return false
	}
	if p.identity != "" {
		return p.identity == l.identity
	}
	if l.settingsLogin {
		// The old aggregate never covered settings.json credentials.
		return false
	}
	env := l.base
	route := providerRoute(provider)
	if p.provider != route {
		n, ok := strings.CutPrefix(p.provider, route+"/")
		window, err := strconv.ParseInt(n, 10, 64)
		if !ok || provider == nil || err != nil || window <= 0 || !provider.Bridged && p.provider != providerKey(provider) {
			return false
		}
		env = compactEnv(slices.Clone(env), map[string]string{nativeWindow: n, "CLAUDE_CODE_MAX_CONTEXT_TOKENS": n})
	}
	return p.environment == environmentDigest(env, true)
}
