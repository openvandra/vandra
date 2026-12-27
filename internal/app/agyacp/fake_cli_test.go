package agyacp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	fakeCLIEnv      = "VANDRA_FAKE_AGY_CLI"
	fakeLockDirEnv  = "VANDRA_FAKE_ACCOUNT_LOCK"
	fakeStartLogEnv = "VANDRA_FAKE_START_LOG"
	fakeDBusDialEnv = "VANDRA_FAKE_DBUS_DIAL"
)

type fakeCLIConfig struct {
	UnifiedStorage       bool               `json:"unified_storage,omitempty"`
	AuthURL              string             `json:"auth_url,omitempty"`
	LoginEmail           string             `json:"login_email,omitempty"`
	TokenPayload         string             `json:"token_payload,omitempty"`
	ForceSignedInEmail   string             `json:"force_signed_in_email,omitempty"`
	FailBeforeURL        string             `json:"fail_before_url,omitempty"`
	FailAfterCode        string             `json:"fail_after_code,omitempty"`
	SkipTokenWrite       bool               `json:"skip_token_write,omitempty"`
	WriteSymlinkToken    bool               `json:"write_symlink_token,omitempty"`
	MutateDefaultHome    string             `json:"mutate_default_home,omitempty"`
	MutateDefaultEmail   string             `json:"mutate_default_email,omitempty"`
	HangBeforeURL        bool               `json:"hang_before_url,omitempty"`
	HangBeforeCode       bool               `json:"hang_before_code,omitempty"`
	FailStatusForHome    string             `json:"fail_status_for_home,omitempty"`
	FailStatusForPayload string             `json:"fail_status_for_payload,omitempty"`
	UsageByHome          map[string]float64 `json:"usage_by_home,omitempty"`
}

type fakeTokenRecord struct {
	Email   string `json:"email"`
	Payload string `json:"payload,omitempty"`
}

func maybeRunFakeHelpers() bool {
	if os.Getenv(fakeDBusDialEnv) != "" {
		runFakeDBusDialer()
		os.Exit(0)
	}
	cfgPath := os.Getenv(fakeCLIEnv)
	if cfgPath == "" || os.Getenv(pluginEnv) != "" {
		return false
	}
	if len(os.Args) < 2 {
		return false
	}
	if dir := os.Getenv(fakeLockDirEnv); dir != "" {
		home := os.Getenv("HOME")
		status := os.Args[1] == "login" && len(os.Args) > 2 && os.Args[2] == "--status"
		discovery := os.Args[1] == "acp" && filepath.Dir(home) != dir
		if strings.HasPrefix(home, dir+string(os.PathSeparator)) && (status || discovery || os.Args[1] == "usage") {
			// ExtraFiles starts at descriptor 3 in the child.
			lock := os.NewFile(3, "account")
			got, err := lock.Stat()
			want, statErr := os.Stat(dir)
			if err != nil || statErr != nil || !os.SameFile(got, want) {
				os.Exit(1)
			}
		}
	}
	switch os.Args[1] {
	case "login":
		os.Exit(runFakeLogin(cfgPath, os.Args[2:]))
	case "usage", "acp":
		cfg := loadFakeCLIConfig(cfgPath)
		if cfg.UnifiedStorage {
			b, err := os.ReadFile(cfg.tokenPath())
			var rec fakeTokenRecord
			if err != nil || json.Unmarshal(b, &rec) != nil || rec.Email == "" {
				os.Exit(1)
			}
		}
		if os.Args[1] == "usage" {
			os.Exit(runFakeUsage(cfg))
		}
	}
	return false
}

func appendStartLog() {
	logPath := os.Getenv(fakeStartLogEnv)
	if logPath == "" {
		return
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = fmt.Fprintf(f, "%s\t%d\n", os.Getenv("HOME"), os.Getpid())
}

func loadFakeCLIConfig(path string) fakeCLIConfig {
	var cfg fakeCLIConfig
	b, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	return cfg
}

func (cfg fakeCLIConfig) tokenPath() string {
	name := "antigravity-oauth-token"
	if cfg.UnifiedStorage && os.Getenv("AGY_CLI_FORCE_FILE_TOKEN_STORAGE") == "1" {
		name += "-unified"
	}
	return filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli", name)
}

func runFakeLogin(cfgPath string, args []string) int {
	cfg := loadFakeCLIConfig(cfgPath)
	home := os.Getenv("HOME")
	tokenPath := cfg.tokenPath()

	if len(args) > 0 && args[0] == "--status" {
		// Emit noisy stderr as real agy does when system keyring is absent.
		_, _ = fmt.Fprintln(os.Stderr, "Warning: secret service unavailable; using file fallback")
		if cfg.ForceSignedInEmail != "" {
			_, _ = fmt.Fprintf(os.Stdout, "Signed in as %s (Google OAuth).\n", cfg.ForceSignedInEmail)
			return 0
		}
		b, err := os.ReadFile(tokenPath)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "Error: not signed in")
			return 1
		}
		var rec fakeTokenRecord
		if json.Unmarshal(b, &rec) != nil || rec.Email == "" {
			_, _ = fmt.Fprintln(os.Stderr, "Error: invalid token")
			return 1
		}
		if cfg.FailStatusForHome != "" && home == cfg.FailStatusForHome && (cfg.FailStatusForPayload == "" || rec.Payload == cfg.FailStatusForPayload) {
			_, _ = fmt.Fprintln(os.Stderr, "Error: simulated status failure")
			return 1
		}
		_, _ = fmt.Fprintf(os.Stdout, "Signed in as %s (Google OAuth).\n", rec.Email)
		return 0
	}

	if len(args) > 0 && args[0] == "--no-browser" {
		if cfg.HangBeforeURL {
			// No URL and no code: wait for the parent to end the login.
			_, _ = bufio.NewReader(os.Stdin).ReadByte()
			return 1
		}
		if cfg.FailBeforeURL != "" {
			_, _ = fmt.Fprintln(os.Stdout, "RAW-STDOUT-SECRET-TOKEN-12345")
			_, _ = fmt.Fprintln(os.Stderr, cfg.FailBeforeURL)
			return 1
		}
		authURL := cfg.AuthURL
		if authURL == "" {
			authURL = "https://accounts.google.com/o/oauth2/v2/auth?client_id=synthetic&state=test"
		}
		_, _ = fmt.Fprintln(os.Stdout, "Open this URL in a browser to sign in with Google:")
		_, _ = fmt.Fprintln(os.Stdout, authURL)
		// Real agy prompts without a trailing newline before reading stdin.
		_, _ = fmt.Fprint(os.Stdout, "Paste the authorization code (or full callback URL) and press Enter: ")

		if cfg.HangBeforeCode {
			select {}
		}

		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		code := strings.TrimSpace(line)
		if err != nil && code == "" {
			_, _ = fmt.Fprintln(os.Stderr, "Error: login cancelled")
			return 1
		}
		if cfg.FailAfterCode != "" {
			_, _ = fmt.Fprintf(os.Stderr, "Error: %s\ncode=%s secret=LEAKME\n", cfg.FailAfterCode, code)
			return 1
		}
		if cfg.MutateDefaultHome != "" {
			defDir := filepath.Join(cfg.MutateDefaultHome, ".gemini", "antigravity-cli")
			_ = os.MkdirAll(defDir, 0o700)
			rec, _ := json.Marshal(fakeTokenRecord{Email: cfg.MutateDefaultEmail, Payload: "mutated"})
			_ = os.WriteFile(filepath.Join(defDir, "antigravity-oauth-token"), rec, 0o600)
		}
		// With no default keychain, login still exits successfully.
		if cfg.SkipTokenWrite || cfg.UnifiedStorage && os.Getenv("AGY_CLI_FORCE_FILE_TOKEN_STORAGE") != "1" {
			return 0
		}
		if err := os.MkdirAll(filepath.Dir(tokenPath), 0o700); err != nil {
			return 1
		}
		if cfg.UnifiedStorage {
			if err := os.WriteFile(tokenPath+"-session", nil, 0o600); err != nil {
				return 1
			}
		}
		if cfg.WriteSymlinkToken {
			outside := filepath.Join(home, "outside-token")
			_ = os.WriteFile(outside, []byte(`{"email":"sym@example.com"}`), 0o600)
			_ = os.Symlink(outside, tokenPath)
			return 0
		}
		email := cfg.LoginEmail
		if email == "" {
			email = "alice@example.com"
		}
		payload := cfg.TokenPayload
		if payload == "" {
			payload = "tok-" + code
		}
		rec, _ := json.Marshal(fakeTokenRecord{Email: email, Payload: payload})
		if err := os.WriteFile(tokenPath, rec, 0o644); err != nil {
			return 1
		}
		return 0
	}

	return 2
}

func runFakeUsage(cfg fakeCLIConfig) int {
	home := os.Getenv("HOME")
	rem, ok := cfg.UsageByHome[home]
	if !ok {
		rem = 0.75
	}
	reset := time.Now().Add(4 * time.Hour).UTC().Format(time.RFC3339)
	payload := map[string]any{
		"status": "SUCCESS",
		"command": map[string]any{
			"name": "usage",
			"data": map[string]any{
				"groups": []any{
					map[string]any{
						"name": "Gemini",
						"buckets": []any{
							map[string]any{
								"id":                 "five-hour",
								"window":             "5h",
								"remaining_fraction": rem,
								"reset_time":         reset,
							},
						},
					},
				},
			},
		},
	}
	b, _ := json.Marshal(payload)
	_, _ = os.Stdout.Write(b)
	return 0
}

// runFakeDBusDialer simulates libdbus session-bus resolution: it dials
// DBUS_SESSION_BUS_ADDRESS when set, and only falls back to $XDG_RUNTIME_DIR/bus
// when DBUS_SESSION_BUS_ADDRESS is empty.
func runFakeDBusDialer() {
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	var sockPath string
	if addr == "" {
		if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
			sockPath = filepath.Join(xdg, "bus")
		}
	} else if after, ok := strings.CutPrefix(addr, "unix:path="); ok {
		sockPath = after
	}
	if sockPath == "" {
		return
	}
	conn, err := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
	if err == nil {
		_ = conn.Close()
	}
}
