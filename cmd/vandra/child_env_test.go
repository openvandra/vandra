package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestChildEnvNodeStartup(t *testing.T) {
	if os.Getenv("VANDRA_TEST_NODE_ENV") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestChildEnvNodeStartup$")
		cmd.Env = append(app.CleanAgentEnv(append(os.Environ(), "CLAUDECODE=1")), "VANDRA_TEST_NODE_ENV=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("node environment: %s: %v", out, err)
		}
		return
	}
	const token = "CLAUDE_CODE_OAUTH_TOKEN"
	t.Setenv(token, "synthetic")
	signIn := app.ClearAgentEnv()
	if !slices.Equal(signIn.Env("claude"), []string{token + "=synthetic"}) {
		t.Fatal("native sign-in lost")
	}
	if _, ok := os.LookupEnv(token); ok {
		t.Fatal("sign-in visible to ordinary children")
	}
	for _, id := range []string{"codex", "pi", "agy", "agy-acp", "omp", ""} {
		if len(signIn.Env(id)) != 0 {
			t.Errorf("shared Claude sign-in with %q", id)
		}
	}
	always := []string{
		"DISABLE_TELEMETRY=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CLAUDE_CODE_ENABLE_TELEMETRY=0",
		"DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_GIT_BASH_PATH=/synthetic/bash", "CLAUDE_CODE_ENABLE_TASKS=1",
		"GEMINI_CLI_HOME=/synthetic/gemini", "OPENAI_LOG=warn", "CODEX_LOG=info", "SYNTHETIC_KEEP=yes",
	}
	user := []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL",
		"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_SUBAGENT_MODEL", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_MAX_CONTEXT_TOKENS",
		"CODEX_HOME", "CODEX_API_KEY", "OPENAI_API_KEY", "openai_base_url",
		"GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "GOOGLE_API_KEY", "GOOGLE_GENAI_USE_VERTEXAI",
	}
	for _, marker := range []string{"", "CLAUDECODE", "CLAUDE_PID", "CLAUDE_EFFORT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_CHILD_NOTES_DIR", "claude_code_messaging_socket", "CODEX_CI", "CODEX_THREAD_ID", "CODEX_SESSION_ID",
		"CODEX_TOOL_CALL_ID", "CODEX_SANDBOX_NETWORK_DISABLED", "VANDRA_BRIDGE_KEY"} {
		name := marker
		if name == "" {
			name = "ordinary"
		}
		t.Run(name, func(t *testing.T) {
			for _, entry := range always {
				k, v, _ := strings.Cut(entry, "=")
				t.Setenv(k, v)
			}
			for _, key := range user {
				t.Setenv(key, "synthetic")
			}
			t.Setenv("ANTHROPIC_BASE_URL", "https://relay.invalid")
			if marker != "" {
				t.Setenv(marker, "1")
			}
			if err := runNode([]string{"--https-listen=:1234"}); err == nil {
				t.Fatal("expected incomplete TLS options to stop startup")
			}
			if marker != "" {
				if _, ok := os.LookupEnv(marker); ok {
					t.Errorf("inherited marker %s", marker)
				}
			}
			for _, entry := range always {
				k, v, _ := strings.Cut(entry, "=")
				if os.Getenv(k) != v {
					t.Errorf("lost %s", k)
				}
			}
			for _, key := range append(user, "ANTHROPIC_BASE_URL") {
				if _, ok := os.LookupEnv(key); ok != (marker == "") {
					t.Errorf("unexpected presence of %s", key)
				}
			}
		})
	}
	for _, marker := range []string{"CLAUDECODE", "CODEX_THREAD_ID", "ANTHROPIC_BASE_URL"} {
		t.Setenv(marker, "http://127.0.0.1:1234/bridges/session")
		t.Setenv(token, "synthetic-parent")
		if len(app.ClearAgentEnv().Env("claude")) != 0 {
			t.Errorf("imported parent sign-in with %s", marker)
		}
	}
}

func TestHostedExitUsesNodeHomes(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "relative-claude")
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "codex"))
	env, err := nodeExitEnv(app.NativeSignIn{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		home := os.Getenv(key)
		if !filepath.IsAbs(home) || !slices.Contains(env, key+"="+home) {
			t.Errorf("Exit does not share the Node's %s", key)
		}
	}
}
