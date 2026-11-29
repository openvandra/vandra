package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

var nodeEnv = []string{"PATH=/bin", "ANTHROPIC_API_KEY=node-key", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDECODE=1", "ANTHROPIC_MODEL=m"}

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
	if providerArgs(nil) != nil {
		t.Fatal("settings without a provider")
	}
}

func TestEndpointKeyIsReadFromItsFile(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "sk-provider")
	env, err := providerEnv(nodeEnv, p)
	if err != nil || !slices.Equal(env, []string{"PATH=/bin", "ANTHROPIC_MODEL=m"}) {
		t.Fatalf("env %v %v", env, err)
	}
	args := providerArgs(p)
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
	if err != nil || !slices.Equal(env, []string{"PATH=/bin", "ANTHROPIC_MODEL=m", "CLAUDE_CODE_OAUTH_TOKEN=oat-token"}) {
		t.Fatalf("env %v %v", env, err)
	}
	args := providerArgs(p)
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
