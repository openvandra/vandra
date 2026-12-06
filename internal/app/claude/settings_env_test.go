package claude

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func writeSettings(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func homeVar(home string) string {
	if runtime.GOOS == "windows" {
		return "USERPROFILE=" + home
	}
	return "HOME=" + home
}

func TestAnEngineReachesTheModelThroughTheUsersProxyAlone(t *testing.T) {
	home := t.TempDir()
	writeSettings(t, filepath.Join(home, ".claude"), `{"env":{
		"HTTPS_PROXY":"http://127.0.0.1:7890","no_proxy":"localhost",
		"NODE_EXTRA_CA_CERTS":"/synthetic/ca.pem","ALL_PROXY":"socks5://from-settings",
		"CLAUDE_CODE_OAUTH_TOKEN":"sk-ant-oat-synthetic","ANTHROPIC_API_KEY":"synthetic-key",
		"ANTHROPIC_BASE_URL":"https://elsewhere.example","SSL_CERT_FILE":7}}`)
	node := []string{homeVar(home), "PATH=/bin", "all_proxy=socks5://from-node"}
	got := settingsNetworkEnv(node)
	want := append(slices.Clone(node), "HTTPS_PROXY=http://127.0.0.1:7890", "NODE_EXTRA_CA_CERTS=/synthetic/ca.pem", "no_proxy=localhost")
	if !slices.Equal(got, want) {
		t.Fatalf("env %v, want %v", got, want)
	}
	for _, e := range got {
		if strings.Contains(e, "synthetic-key") || strings.Contains(e, "oat-synthetic") || strings.Contains(e, "elsewhere") {
			t.Fatalf("a key that is not the network's was passed: %q", e)
		}
	}
}

func TestUnreadableSettingsLeaveTheEngineAsTheNodeIs(t *testing.T) {
	config := t.TempDir()
	node := []string{"CLAUDE_CONFIG_DIR=" + config, "PATH=/bin"}
	for name, body := range map[string]string{
		"missing":   "",
		"malformed": `{"env":{"HTTPS_PROXY":`,
		"too large": `{"env":{"HTTPS_PROXY":"http://p"}}` + strings.Repeat(" ", maxSettingsFile),
	} {
		_ = os.Remove(filepath.Join(config, "settings.json"))
		if body != "" {
			writeSettings(t, config, body)
		}
		if got := settingsNetworkEnv(node); !slices.Equal(got, node) {
			t.Fatalf("%s: env %v", name, got)
		}
	}
	// Claude Code's own folder, where the user moved it.
	writeSettings(t, config, `{"env":{"HTTP_PROXY":"http://p"}}`)
	if got := settingsNetworkEnv(node); !slices.Contains(got, "HTTP_PROXY=http://p") {
		t.Fatalf("CLAUDE_CONFIG_DIR's settings were not read: %v", got)
	}
}
