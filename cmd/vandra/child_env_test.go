package main

import (
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
)

func TestChildEnvNodeStartup(t *testing.T) {
	if os.Getenv("VANDRA_TEST_NODE_ENV") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestChildEnvNodeStartup$")
		cmd.Env = append(app.CleanAgentEnv(os.Environ()), "VANDRA_TEST_NODE_ENV=1")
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
	for _, marker := range []string{"CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "ANTHROPIC_BASE_URL"} {
		t.Setenv(marker, "http://127.0.0.1:1234/bridges/session")
		t.Setenv(token, "synthetic-parent")
		if len(app.ClearAgentEnv().Env("claude")) != 0 {
			t.Errorf("imported parent sign-in with %s", marker)
		}
	}
	keys := []string{token, "CLAUDECODE", "CLAUDE_PID", "CLAUDE_EFFORT", "CLAUDE_CONFIG_DIR",
		"CLAUDE_CODE_CHILD_NOTES_DIR", "ANTHROPIC_MODEL", "anthropic_base_url", "DISABLE_TELEMETRY",
		"CODEX_HOME", "CODEX_CI", "CODEX_THREAD_ID", "CODEX_SESSION_ID", "CODEX_TOOL_CALL_ID", "OPENAI_BASE_URL",
		"GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL"}
	for _, key := range keys {
		t.Setenv(key, "synthetic")
	}
	t.Setenv("SYNTHETIC_KEEP", "yes")
	if err := runNode([]string{"--https-listen=:1234"}); err == nil {
		t.Fatal("expected incomplete TLS options to stop startup")
	}
	for _, key := range keys {
		if _, ok := os.LookupEnv(key); ok {
			t.Errorf("inherited %s", key)
		}
	}
	if os.Getenv("SYNTHETIC_KEEP") != "yes" {
		t.Fatal("unrelated setting removed")
	}
}
