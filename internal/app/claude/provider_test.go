package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

var nodeEnv = []string{"PATH=/bin", "ANTHROPIC_API_KEY=node-key", "CLAUDE_CODE_USE_BEDROCK=1", "ANTHROPIC_MODEL=m"}

func secretProvider(t *testing.T, kind apppb.ProviderKind, secret string) *app.Provider {
	// A directory with a space and a quote, as a path may have.
	dir := filepath.Join(t.TempDir(), "it's here")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "p")
	if err := os.WriteFile(file, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	return &app.Provider{ID: "p", Kind: kind, BaseURL: "https://relay.example", SecretFile: file}
}

func TestWithoutAProviderTheNodesSignInStays(t *testing.T) {
	env, err := providerEnv(nodeEnv, nil)
	if err != nil || !slices.Equal(env, []string{"PATH=/bin", "ANTHROPIC_API_KEY=node-key", "CLAUDE_CODE_USE_BEDROCK=1", "ANTHROPIC_MODEL=m"}) {
		t.Fatalf("env %v %v", env, err)
	}
	if mustSettings(t, nil, "") != nil {
		t.Fatal("settings without a provider")
	}
}

func TestEndpointKeyIsReadFromItsFile(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "sk-provider")
	env, err := providerEnv(nodeEnv, p)
	if err != nil || !slices.Equal(env, []string{"PATH=/bin", "ANTHROPIC_MODEL=m"}) {
		t.Fatalf("env %v %v", env, err)
	}
	args := mustSettings(t, p, "")
	if len(args) != 2 || args[0] != "--settings" || strings.Contains(args[1], "sk-provider") {
		t.Fatalf("args %v", args)
	}
	var settings struct {
		APIKeyHelper string            `json:"apiKeyHelper"`
		Env          map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(args[1]), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Env["ANTHROPIC_BASE_URL"] != "https://relay.example" || settings.Env["ANTHROPIC_AUTH_TOKEN"] != "" || len(settings.Env) != len(authVars) {
		t.Fatalf("settings env %v", settings.Env)
	}
	// The helper is a shell command: it prints the key whatever the path.
	out, err := runShell(settings.APIKeyHelper)
	if err != nil || out != "sk-provider" {
		t.Fatalf("helper %q printed %q, %v", settings.APIKeyHelper, out, err)
	}
}

func TestAccountTokenGoesInTheEnvironment(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, "oat-token")
	env, err := providerEnv(nodeEnv, p)
	if err != nil || !slices.Equal(env, []string{"PATH=/bin", "CLAUDE_CODE_OAUTH_TOKEN=oat-token"}) {
		t.Fatalf("env %v %v", env, err)
	}
	args := mustSettings(t, p, "")
	if strings.Contains(args[1], "oat-token") || strings.Contains(args[1], "CLAUDE_CODE_OAUTH_TOKEN") || strings.Contains(args[1], "apiKeyHelper") {
		t.Fatalf("args %v", args)
	}
	// One whose token is gone does not start signed in as the Node.
	if err := os.Remove(p.SecretFile); err != nil {
		t.Fatal(err)
	}
	if _, err := providerEnv(nodeEnv, p); err == nil {
		t.Fatal("started without its token")
	}
}

func TestABridgedClaudeCodeSendsNoTelemetryFromThisNode(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "vs-session-key")
	settingsEnv := func() map[string]string {
		var settings struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(mustSettings(t, p, "")[1]), &settings); err != nil {
			t.Fatal(err)
		}
		return settings.Env
	}
	// An endpoint called from here keeps the user's choice.
	if env := settingsEnv(); env["DISABLE_TELEMETRY"] != "" || env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] != "" {
		t.Fatalf("an endpoint called from here was quieted: %v", env)
	}
	p.Bridged = true
	// Over the Node's environment and the user's settings alike.
	env, err := providerEnv(append(nodeEnv, "DISABLE_TELEMETRY=0", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=", "CLAUDE_CODE_ENABLE_TELEMETRY=1"), p)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"DISABLE_TELEMETRY=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CLAUDE_CODE_ENABLE_TELEMETRY=0"} {
		k, v, _ := strings.Cut(q, "=")
		if !slices.Contains(env, q) || slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, k+"=") && e != q }) || settingsEnv()[k] != v {
			t.Fatalf("%s not set: env %v, settings %v", q, env, settingsEnv())
		}
	}
}

// A bridged Claude Code names each of its aliases as itself, over the
// Node's environment and the user's settings alike, so that a request
// carries "opus" as picked and a background one "haiku"; no small-model
// name of the Node's goes before them. One calling an endpoint from here
// keeps the user's.
func TestABridgedClaudeCodeSendsItsAliasesAsPicked(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "vs-session-key")
	node := append(slices.Clone(nodeEnv), "ANTHROPIC_DEFAULT_OPUS_MODEL=claude-node-opus", "ANTHROPIC_SMALL_FAST_MODEL=claude-node-small")
	settingsEnv := func() map[string]string {
		var settings struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(mustSettings(t, p, "")[1]), &settings); err != nil {
			t.Fatal(err)
		}
		return settings.Env
	}
	if _, set := settingsEnv()["ANTHROPIC_DEFAULT_OPUS_MODEL"]; set {
		t.Fatal("an endpoint called from here had its aliases named")
	}
	p.Bridged = true
	env, err := providerEnv(node, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"opus", "sonnet", "haiku", "fable"} {
		k := "ANTHROPIC_DEFAULT_" + strings.ToUpper(alias) + "_MODEL"
		if !slices.Contains(env, k+"="+alias) || slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, k+"=") && e != k+"="+alias }) || settingsEnv()[k] != alias {
			t.Fatalf("%s not %s: env %v, settings %v", k, alias, env, settingsEnv())
		}
	}
	if slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "ANTHROPIC_SMALL_FAST_MODEL=") }) {
		t.Fatalf("the Node's small model kept: %v", env)
	}
}

func TestAnIdleProcessStartedUnquietedIsNotUsedForABridge(t *testing.T) {
	p := &app.Provider{ID: "bridge", BaseURL: "http://127.0.0.1:1/bridges/bridge", SecretFile: "/k"}
	before := providerKey(p)
	p.Bridged = true
	if providerKey(p) == before {
		t.Fatal("a process started without quieting would be used again")
	}
	// One carrying work still goes on with the same provider.
	if providerOf(providerKey(p)) != providerOf(before) {
		t.Fatal("quieting named another provider")
	}
}

// A bridged Claude Code is told the window of the model answering, both
// ways Claude Code documents (for a name it recognizes and one it does
// not), and none when it is not known; another window is another process.
func TestCompactLineProviderCapacityPreservesPreference(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "vs-session-key")
	p.Bridged = true
	env, err := providerEnv(nodeEnv, p)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(env, func(e string) bool {
		return strings.HasPrefix(e, "CLAUDE_CODE_MAX_CONTEXT_TOKENS=") || strings.HasPrefix(e, "CLAUDE_CODE_AUTO_COMPACT_WINDOW=")
	}) {
		t.Fatalf("an unknown window was set: %v", env)
	}
	unknown := providerKey(p)
	for _, capacity := range []int64{200000, 1000000} {
		p.ContextWindow = capacity
		for _, preference := range []string{"", "120000", "333000"} {
			inherited := append(nodeEnv, "CLAUDE_CODE_MAX_CONTEXT_TOKENS=20")
			if preference != "" {
				inherited = append(inherited, "CLAUDE_CODE_AUTO_COMPACT_WINDOW="+preference)
			}
			env, err = providerEnv(inherited, p)
			if err != nil || !slices.Contains(env, fmt.Sprintf("CLAUDE_CODE_MAX_CONTEXT_TOKENS=%d", capacity)) || slices.Contains(env, "CLAUDE_CODE_MAX_CONTEXT_TOKENS=20") {
				t.Fatalf("wrong capacity for %d: %v", capacity, err)
			}
			var got string
			for _, entry := range env {
				if v, ok := strings.CutPrefix(entry, "CLAUDE_CODE_AUTO_COMPACT_WINDOW="); ok {
					got = v
				}
			}
			if got != preference {
				t.Errorf("capacity %d changed preference %q to %q", capacity, preference, got)
			}
		}
	}
	if providerKey(p) == unknown {
		t.Fatal("a process started without the window would be used with it")
	}
}

func TestChildEnvAccountAliases(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, "synthetic")
	keys := []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"}
	env := []string{"anthropic_base_url=https://example.invalid"}
	for _, k := range keys {
		env = append(env, strings.ToLower(k)+"=wrong")
	}
	got, err := providerEnv(env, p)
	if err != nil || !slices.Equal(got, []string{"CLAUDE_CODE_OAUTH_TOKEN=synthetic"}) {
		t.Error("account inherited routing or model overrides")
	}
	settings := providerSettings(p)["env"].(map[string]string)
	for _, k := range keys {
		if v, ok := settings[k]; !ok || v != "" {
			t.Errorf("missing reset for %s", k)
		}
	}
}
