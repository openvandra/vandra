//go:build linux || darwin

package agyacp

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

func accountProvider(id string) *app.Provider {
	return &app.Provider{ID: id, Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}
}

func testHoldsDir(t *testing.T) string {
	t.Helper()
	// t.TempDir can exceed the Unix socket path limit.
	dir, err := os.MkdirTemp("", "vh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func writeFakeCLIConfig(t *testing.T, cfg fakeCLIConfig) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-cli.json")
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeSyntheticToken(t *testing.T, home, email, payload string) string {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(fakeTokenRecord{Email: email, Payload: payload})
	p := filepath.Join(dir, oauthTokenFile)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func newTestAgent(t *testing.T, dir, realHome string, acpOpts fakeacp.Options, cliCfg fakeCLIConfig, extraEnv ...string) (*Agent, string) {
	t.Helper()
	cfgPath := writeFakeCLIConfig(t, cliCfg)
	acpJSON, err := json.Marshal(acpOpts)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{
		"HOME=" + realHome,
		"PATH=" + os.Getenv("PATH"),
		fakeEnv + "=" + string(acpJSON),
		fakeCLIEnv + "=" + cfgPath,
	}
	env = append(env, extraEnv...)
	a, err := New(ctx(t), Config{
		Path:       os.Args[0],
		Dir:        dir,
		Version:    "1.2.3",
		AgyVersion: "1.6.4",
		Home:       filepath.Join(realHome, ".gemini", "antigravity-cli"),
		Env:        env,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, cfgPath
}

func TestPrepareAccountHomeRejectsSymlinks(t *testing.T) {
	outside := t.TempDir()
	realHome := t.TempDir()
	id := uri.NewID().String()

	cases := []struct {
		name  string
		setup func(pluginDir string)
	}{
		{
			name: "accounts dir is symlink",
			setup: func(pluginDir string) {
				if err := os.Symlink(outside, filepath.Join(pluginDir, "accounts")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "account id dir is symlink",
			setup: func(pluginDir string) {
				if err := os.MkdirAll(filepath.Join(pluginDir, "accounts"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(pluginDir, "accounts", id)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "home dir is symlink",
			setup: func(pluginDir string) {
				if err := os.MkdirAll(filepath.Join(pluginDir, "accounts", id), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(pluginDir, "accounts", id, "home")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: ".gemini dir is symlink",
			setup: func(pluginDir string) {
				if err := os.MkdirAll(filepath.Join(pluginDir, "accounts", id, "home"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(pluginDir, "accounts", id, "home", ".gemini")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "antigravity-cli dir is symlink",
			setup: func(pluginDir string) {
				if err := os.MkdirAll(filepath.Join(pluginDir, "accounts", id, "home", ".gemini"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(pluginDir, "accounts", id, "home", ".gemini", "antigravity-cli")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: ".config dir is symlink",
			setup: func(pluginDir string) {
				if err := os.MkdirAll(filepath.Join(pluginDir, "accounts", id, "home", ".gemini", "antigravity-cli"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(pluginDir, "accounts", id, "home", ".config")); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pluginDir := t.TempDir()
			tc.setup(pluginDir)
			a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})
			if _, _, _, _, err := a.prepareAccountHome(id, false); err == nil {
				t.Fatalf("prepareAccountHome accepted %s", tc.name)
			}
			if _, err := a.AccountProbe(ctx(t), id, false); err == nil && tc.name != ".config dir is symlink" {
				t.Fatalf("AccountProbe accepted %s", tc.name)
			}
		})
	}

	// Token file replaced with a symlink must be rejected by AccountProbe and AccountSignIn.
	t.Run("token file is symlink", func(t *testing.T) {
		pluginDir := t.TempDir()
		a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})
		settingsDir := filepath.Join(pluginDir, "accounts", id, "home", ".gemini", "antigravity-cli")
		if err := os.MkdirAll(settingsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(outside, "real-token")
		if err := os.WriteFile(sentinel, []byte(`{"email":"default@example.com"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(sentinel, filepath.Join(settingsDir, oauthTokenFile)); err != nil {
			t.Fatal(err)
		}
		if _, err := a.AccountProbe(ctx(t), id, false); err == nil {
			t.Fatal("AccountProbe accepted symlinked token file")
		}
		res, err := a.AccountSignIn(ctx(t), id, "default@example.com", func(context.Context, app.SignInChallenge) (string, error) {
			t.Fatal("challenge must not run when target token is a symlink")
			return "", nil
		})
		if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInFailed {
			t.Fatalf("AccountSignIn on symlinked token = %+v, %v", res, err)
		}
		if got, err := os.ReadFile(sentinel); err != nil || !strings.Contains(string(got), "default@example.com") {
			t.Fatalf("sentinel modified: %q, %v", got, err)
		}
	})
}

func TestSymlinkAllowlistReadlinkAndSafeDelete(t *testing.T) {
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	id := uri.NewID().String()

	sentinelFile := filepath.Join(realHome, ".gitconfig")
	if err := os.WriteFile(sentinelFile, []byte("[user]\nname = Test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(realHome, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realHome, ".ssh", "sentinel"), []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(realHome, ".config", "gh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(realHome, ".config", "gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(realHome, "Library"), 0o700); err != nil {
		t.Fatal(err)
	}

	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})
	_, acctHome, _, _, err := a.prepareAccountHome(id, false)
	if err != nil {
		t.Fatal(err)
	}

	// Allowlisted entries are symlinked to realHome.
	for _, rel := range []string{".gitconfig", ".ssh", filepath.Join(".config", "gh")} {
		got, err := os.Readlink(filepath.Join(acctHome, rel))
		want := filepath.Join(realHome, rel)
		if err != nil || got != want {
			t.Fatalf("symlink %s -> %q (%v), want %q", rel, got, err, want)
		}
	}
	// Forbidden paths must never be symlinked.
	if fi, err := os.Lstat(filepath.Join(acctHome, ".gemini")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf(".gemini must be a real dir: %v, %v", fi, err)
	}
	if _, err := os.Lstat(filepath.Join(acctHome, ".config", "gemini")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".config/gemini must not exist: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(acctHome, "Library")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Library must not exist: %v", err)
	}

	// GIT_CONFIG_GLOBAL is set only when $REAL_HOME/.gitconfig exists.
	envWithGit := a.accountEnv(acctHome, "")
	if got := envValue(envWithGit, "GIT_CONFIG_GLOBAL"); got != sentinelFile {
		t.Fatalf("GIT_CONFIG_GLOBAL = %q, want %q", got, sentinelFile)
	}
	noGitHome := t.TempDir()
	aNoGit, _ := newTestAgent(t, t.TempDir(), noGitHome, fakeOptions(t, googleTier), fakeCLIConfig{})
	if got := envValue(aNoGit.accountEnv(acctHome, ""), "GIT_CONFIG_GLOBAL"); got != "" {
		t.Fatalf("GIT_CONFIG_GLOBAL set without .gitconfig: %q", got)
	}

	// Poison a symlink target; prepareAccountHome must repair it via Readlink.
	gitLink := filepath.Join(acctHome, ".gitconfig")
	_ = os.Remove(gitLink)
	if err := os.Symlink(filepath.Join(t.TempDir(), "bogus"), gitLink); err != nil {
		t.Fatal(err)
	}
	// A real file placed inside acctHome must not be destroyed.
	realNpmrc := filepath.Join(acctHome, ".npmrc")
	if err := os.WriteFile(filepath.Join(realHome, ".npmrc"), []byte("real"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(realNpmrc, []byte("custom-in-account"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := a.prepareAccountHome(id, false); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(gitLink); err != nil || got != sentinelFile {
		t.Fatalf("repaired symlink = %q (%v), want %q", got, err, sentinelFile)
	}
	if b, err := os.ReadFile(realNpmrc); err != nil || string(b) != "custom-in-account" {
		t.Fatalf("real file in acctHome overwritten: %q, %v", b, err)
	}

	// AccountDelete must remove acctDir without following symlinks into realHome.
	if err := a.AccountDelete(ctx(t), id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(pluginDir, "accounts", id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("account dir not deleted: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(realHome, ".ssh", "sentinel")); err != nil || string(b) != "keep-me" {
		t.Fatalf("sentinel damaged by AccountDelete: %q, %v", b, err)
	}
	if err := os.Symlink(realHome, filepath.Join(pluginDir, "accounts", id)); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountDelete(ctx(t), id); err == nil {
		t.Fatal("AccountDelete accepted a symlink in place of the account directory")
	}

	// Invalid / traversal IDs are rejected everywhere.
	for _, bad := range []string{"", "../escape", "not-valid-id", "a/b"} {
		if err := a.AccountDelete(ctx(t), bad); err == nil {
			t.Errorf("AccountDelete accepted %q", bad)
		}
		if _, err := a.AccountProbe(ctx(t), bad, false); err == nil {
			t.Errorf("AccountProbe accepted %q", bad)
		}
		if _, err := a.AccountSignIn(ctx(t), bad, "", func(context.Context, app.SignInChallenge) (string, error) { return "", nil }); err == nil {
			t.Errorf("AccountSignIn accepted %q", bad)
		}
		if _, err := a.AccountPlanLimits(ctx(t), accountProvider(bad), false); err == nil {
			t.Errorf("AccountPlanLimits accepted %q", bad)
		}
	}
}

func TestLinuxDBusIsolationBlocksXDGRuntimeBus(t *testing.T) {
	// Keep socket path short for Unix sun_path limits.
	xdgDir, err := os.MkdirTemp("", "vdbus-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(xdgDir) })

	busPath := filepath.Join(xdgDir, "bus")
	ln, err := net.Listen("unix", busPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	var dialed atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dialed.Add(1)
			_ = c.Close()
		}
	}()

	realHome := t.TempDir()
	a, _ := newTestAgent(t, t.TempDir(), realHome, fakeOptions(t, googleTier), fakeCLIConfig{},
		"XDG_RUNTIME_DIR="+xdgDir,
		"DBUS_SESSION_BUS_ADDRESS=unix:path="+busPath,
		"GNOME_KEYRING_CONTROL=/tmp/fake-kr",
		"GNOME_KEYRING_PID=99999",
		"KWALLET_PAM_KEY=secret",
		"GEMINI_API_KEY=host-secret",
		"GOOGLE_API_KEY=host-secret-2",
		"GOOGLE_GEMINI_BASE_URL=https://example.invalid",
		"GOOGLE_GENAI_USE_VERTEXAI=true",
	)
	a.wrapOS = "linux"

	acctHome := t.TempDir()
	env := a.accountEnv(acctHome, "")
	if got := envValue(env, "DBUS_SESSION_BUS_ADDRESS"); got != "unix:path=/dev/null" {
		t.Fatalf("DBUS_SESSION_BUS_ADDRESS = %q, want unix:path=/dev/null", got)
	}
	for _, stripped := range []string{
		"GNOME_KEYRING_CONTROL", "GNOME_KEYRING_PID", "KWALLET_PAM_KEY",
		"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_GEMINI_BASE_URL", "GOOGLE_GENAI_USE_VERTEXAI",
	} {
		if got := envValue(env, stripped); got != "" {
			t.Errorf("%s was not stripped: %q", stripped, got)
		}
	}

	// Run a subprocess simulating libdbus fallback under the isolated env and
	// confirm it never connects to $XDG_RUNTIME_DIR/bus.
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(env, fakeDBusDialEnv+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("dbus probe failed: %v (%s)", err, out)
	}
	if n := dialed.Load(); n != 0 {
		t.Fatalf("child connected to $XDG_RUNTIME_DIR/bus %d times, want 0", n)
	}
}

func TestDarwinWrappersRestoreHomeAndPreserveIsolation(t *testing.T) {
	// Include both a space and a single quote in realHome to test POSIX quoting.
	realHome := filepath.Join(t.TempDir(), "user's home")
	if err := os.MkdirAll(realHome, 0o700); err != nil {
		t.Fatal(err)
	}
	pluginDir := t.TempDir()
	realBinDir := t.TempDir()
	for _, tool := range []string{"git", "gh"} {
		script := "#!/bin/sh\nprintf 'TOOL=%s\\nHOME=%s\\nXDG_CONFIG_HOME=%s\\nXDG_DATA_HOME=%s\\nXDG_CACHE_HOME=%s\\nXDG_STATE_HOME=%s\\n' " + tool + " \"$HOME\" \"${XDG_CONFIG_HOME-UNSET}\" \"${XDG_DATA_HOME-UNSET}\" \"${XDG_CACHE_HOME-UNSET}\" \"${XDG_STATE_HOME-UNSET}\"\nfor a in \"$@\"; do printf 'ARG=<%s>\\n' \"$a\"; done\n"
		if err := os.WriteFile(filepath.Join(realBinDir, tool), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Place a decoy wrapper inside another account's bin earlier on PATH, PLUS
	// a symlink in an external dir pointing into accounts/, to verify
	// lookPathExcluding skips both direct accounts/ entries and symlink targets.
	otherID := uri.NewID().String()
	decoyBin := filepath.Join(pluginDir, "accounts", otherID, "bin")
	if err := os.MkdirAll(decoyBin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(decoyBin, "git"), []byte("#!/bin/sh\necho DECOY\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	symlinkDir := t.TempDir()
	if err := os.Symlink(filepath.Join(decoyBin, "git"), filepath.Join(symlinkDir, "git")); err != nil {
		t.Fatal(err)
	}

	origXDGConfig := filepath.Join(realHome, "custom-xdg-cfg")
	origXDGData := filepath.Join(realHome, "custom-xdg-data")
	pathEnv := decoyBin + string(os.PathListSeparator) + symlinkDir + string(os.PathListSeparator) + realBinDir
	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{},
		"PATH="+pathEnv,
		"XDG_CONFIG_HOME="+origXDGConfig,
		"XDG_DATA_HOME="+origXDGData,
	)
	a.wrapOS = "darwin"

	id := uri.NewID().String()
	_, acctHome, _, wrapperBin, err := a.prepareAccountHome(id, true)
	if err != nil {
		t.Fatal(err)
	}
	acpEnv := a.accountEnv(acctHome, wrapperBin)
	planEnv := a.accountEnv(acctHome, "")

	// All 4 XDG variables are stripped from added-account environments.
	for _, xdg := range xdgVars {
		if _, present := envLookup(acpEnv, xdg); present {
			t.Errorf("acpEnv did not strip %s", xdg)
		}
		if _, present := envLookup(planEnv, xdg); present {
			t.Errorf("planEnv did not strip %s", xdg)
		}
	}

	// planEnv (used for agy login / agy usage) must NOT contain wrapperBin.
	if strings.Contains(envValue(planEnv, "PATH"), wrapperBin) {
		t.Fatalf("planEnv PATH leaked wrapperBin: %q", envValue(planEnv, "PATH"))
	}

	// Wrapped git and gh restore realHome, restore set XDG vars, unset unset XDG
	// vars (even if set inside the session), and preserve args with spaces/quotes.
	for _, tool := range []string{"git", "gh"} {
		cmd := exec.Command("/bin/sh", "-c", `XDG_CACHE_HOME=/tmp/polluted XDG_STATE_HOME=/tmp/polluted `+tool+` "arg with spaces" "it's quoted"`)
		cmd.Env = acpEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s wrapper failed: %v\n%s", tool, err, out)
		}
		got := string(out)
		if !strings.Contains(got, "TOOL="+tool+"\n") ||
			!strings.Contains(got, "HOME="+realHome+"\n") ||
			!strings.Contains(got, "XDG_CONFIG_HOME="+origXDGConfig+"\n") ||
			!strings.Contains(got, "XDG_DATA_HOME="+origXDGData+"\n") ||
			!strings.Contains(got, "XDG_CACHE_HOME=UNSET\n") ||
			!strings.Contains(got, "XDG_STATE_HOME=UNSET\n") ||
			!strings.Contains(got, "ARG=<arg with spaces>\n") ||
			!strings.Contains(got, "ARG=<it's quoted>\n") {
			t.Fatalf("%s unexpected output:\n%s", tool, got)
		}
	}

	// Ordinary commands (and agy itself) still see isolated acctHome.
	cmd := exec.Command("/bin/sh", "-c", `printf '%s' "$HOME"`)
	cmd.Env = acpEnv
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != acctHome {
		t.Fatalf("ordinary command HOME = %q (%v), want %q", out, err, acctHome)
	}

	// Removing real gh and re-preparing cleans up stale gh wrapper.
	if err := os.Remove(filepath.Join(realBinDir, "gh")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := a.prepareAccountHome(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(wrapperBin, "gh")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale gh wrapper not removed: %v", err)
	}
}

// signInDeadline expires at a chosen point independent of subprocess timing.
type signInDeadline struct {
	context.Context
	done chan struct{}
}

func (d signInDeadline) Done() <-chan struct{} { return d.done }
func (d signInDeadline) Err() error {
	select {
	case <-d.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func checkNoLoginStaging(t *testing.T, pluginDir, id string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(pluginDir, "accounts", id))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".login-") {
			t.Fatalf("leftover staging dir: %s", e.Name())
		}
	}
}

func TestAccountSignInFlowsAndSelfChecks(t *testing.T) {
	t.Run("happy path and probe", func(t *testing.T) {
		realHome := t.TempDir()
		pluginDir := t.TempDir()
		writeSyntheticToken(t, realHome, "default@example.com", "default-tok")

		id := uri.NewID().String()
		a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{
			LoginEmail:   "alice@example.com",
			TokenPayload: "tok-v1",
		})

		var gotURL string
		res, err := a.AccountSignIn(ctx(t), id, "", func(_ context.Context, ch app.SignInChallenge) (string, error) {
			gotURL = ch.URL
			return "auth-code-123", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !res.GetSignedIn() || res.GetProblem() != "" {
			t.Fatalf("sign-in failed: %+v", res)
		}
		if !strings.HasPrefix(gotURL, "https://accounts.google.com/") {
			t.Fatalf("challenge URL = %q", gotURL)
		}
		if res.GetAccount().GetEmail() != "alice@example.com" || res.GetAccount().GetLabel() != "Google AI Pro" {
			t.Fatalf("account = %+v", res.GetAccount())
		}
		if !res.GetRestrictions().GetRestricted() {
			t.Fatalf("expected personal restrictions, got %+v", res.GetRestrictions())
		}
		if len(res.GetModels()) != 3 {
			t.Fatalf("models = %v, want 3", res.GetModels())
		}
		// Token file permissions must be 0600 and staging dirs cleaned up.
		tokPath := filepath.Join(pluginDir, "accounts", id, "home", ".gemini", "antigravity-cli", oauthTokenFile)
		fi, err := os.Lstat(tokPath)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("token file stat = %v, %v", fi, err)
		}
		entries, _ := os.ReadDir(filepath.Join(pluginDir, "accounts", id))
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".login-") {
				t.Fatalf("leftover staging dir: %s", e.Name())
			}
		}
	})

	t.Run("invalid URL rejected", func(t *testing.T) {
		for _, badURL := range []string{
			"https://evil.example/oauth",
			"http://accounts.google.com/o/oauth2/v2/auth",
			"https://accounts.google.com.evil.example/auth",
		} {
			realHome := t.TempDir()
			pluginDir := t.TempDir()
			id := uri.NewID().String()
			a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{AuthURL: badURL})
			res, err := a.AccountSignIn(ctx(t), id, "", func(context.Context, app.SignInChallenge) (string, error) {
				t.Fatalf("challenge called for invalid URL %q", badURL)
				return "", nil
			})
			if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInInvalidURL {
				t.Fatalf("%q: got %+v, %v; want %q", badURL, res, err, errSignInInvalidURL)
			}
		}
	})

	t.Run("pre-check isolated home already signed in", func(t *testing.T) {
		a, _ := newTestAgent(t, t.TempDir(), t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{
			ForceSignedInEmail: "leaked@example.com",
		})
		res, err := a.AccountSignIn(ctx(t), uri.NewID().String(), "", func(context.Context, app.SignInChallenge) (string, error) {
			t.Fatal("challenge must not run when isolated home is already signed in")
			return "", nil
		})
		if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInAlreadyIsolated {
			t.Fatalf("got %+v, %v", res, err)
		}
	})

	t.Run("missing or symlinked token file rejected", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			cfg  fakeCLIConfig
		}{
			{"missing", fakeCLIConfig{SkipTokenWrite: true}},
			{"symlink", fakeCLIConfig{WriteSymlinkToken: true}},
			{"unified symlink", fakeCLIConfig{UnifiedStorage: true, WriteSymlinkToken: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, _ := newTestAgent(t, t.TempDir(), t.TempDir(), fakeOptions(t, googleTier), tc.cfg)
				res, err := a.AccountSignIn(ctx(t), uri.NewID().String(), "", func(context.Context, app.SignInChallenge) (string, error) {
					return "code", nil
				})
				if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInNoCredFile {
					t.Fatalf("got %+v, %v", res, err)
				}
			})
		}
	})

	t.Run("default login changed aborts with fixed message", func(t *testing.T) {
		realHome := t.TempDir()
		pluginDir := t.TempDir()
		writeSyntheticToken(t, realHome, "default@example.com", "orig")
		id := uri.NewID().String()
		a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{
			LoginEmail:         "alice@example.com",
			MutateDefaultHome:  realHome,
			MutateDefaultEmail: "oops@example.com",
		})
		res, err := a.AccountSignIn(ctx(t), id, "", func(context.Context, app.SignInChallenge) (string, error) {
			return "code", nil
		})
		if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInDefaultChanged {
			t.Fatalf("got %+v, %v; want %q", res, err, errSignInDefaultChanged)
		}
		// Target account must not have received a token.
		tokPath := filepath.Join(pluginDir, "accounts", id, "home", ".gemini", "antigravity-cli", oauthTokenFile)
		if _, err := os.Lstat(tokPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target token should not exist: %v", err)
		}
	})

	t.Run("timeout before the login URL", func(t *testing.T) {
		pluginDir := t.TempDir()
		id := uri.NewID().String()
		a, _ := newTestAgent(t, pluginDir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{HangBeforeURL: true})
		a.signInTimeout = 200 * time.Millisecond
		caller := ctx(t)
		res, err := a.AccountSignIn(caller, id, "", func(context.Context, app.SignInChallenge) (string, error) {
			t.Error("challenge started without a login URL")
			return "", context.Canceled
		})
		if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInTimeout {
			t.Fatalf("timeout before URL got %+v, %v", res, err)
		}
		if err := caller.Err(); err != nil {
			t.Fatalf("caller expired before login timed out: %v", err)
		}
		checkNoLoginStaging(t, pluginDir, id)
	})

	t.Run("login timeout during the challenge", func(t *testing.T) {
		pluginDir := t.TempDir()
		id := uri.NewID().String()
		a, _ := newTestAgent(t, pluginDir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{})
		// Login includes starting the subprocess. Give it room under -race
		// while keeping its deadline well inside the caller's 20 seconds.
		a.signInTimeout = 5 * time.Second
		caller := ctx(t)
		outer, _ := caller.Deadline()
		returned := make(chan struct{})
		res, err := a.AccountSignIn(caller, id, "", func(chCtx context.Context, ch app.SignInChallenge) (string, error) {
			defer close(returned)
			if chCtx.Err() != nil || !ch.Expires.Before(outer) || !time.Now().Before(ch.Expires) {
				t.Errorf("expected a live challenge with its own deadline, got %v, %v", ch.Expires, chCtx.Err())
			}
			<-chCtx.Done()
			if time.Now().Before(ch.Expires) {
				t.Error("challenge canceled before the login deadline")
			}
			return "", chCtx.Err()
		})
		if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInTimeout {
			t.Fatalf("timeout during challenge got %+v, %v", res, err)
		}
		if err := caller.Err(); err != nil {
			t.Fatalf("caller expired during the challenge: %v", err)
		}
		select {
		case <-returned:
		default:
			t.Fatal("login returned without waiting for the challenge to finish")
		}
		checkNoLoginStaging(t, pluginDir, id)
	})

	t.Run("cancel and timeout clean staging and leak nothing", func(t *testing.T) {
		realHome := t.TempDir()
		pluginDir := t.TempDir()
		id := uri.NewID().String()
		a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{HangBeforeCode: true})

		deadline := signInDeadline{ctx(t), make(chan struct{})}
		expire := sync.OnceFunc(func() { close(deadline.done) })
		stop := context.AfterFunc(deadline.Context, expire)
		defer stop()
		var challengeCanceled, challengeReturned atomic.Bool
		res, err := a.AccountSignIn(deadline, id, "", func(chCtx context.Context, _ app.SignInChallenge) (string, error) {
			defer challengeReturned.Store(true)
			if chCtx.Err() != nil {
				t.Error("challenge already canceled on entry")
			}
			expire()
			<-chCtx.Done()
			challengeCanceled.Store(true)
			return "", chCtx.Err()
		})
		if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInTimeout {
			t.Fatalf("timeout got %+v, %v", res, err)
		}
		if !challengeCanceled.Load() || !challengeReturned.Load() {
			t.Fatalf("challenge did not observe cancel and return before AccountSignIn exited: canceled=%v returned=%v", challengeCanceled.Load(), challengeReturned.Load())
		}
		checkNoLoginStaging(t, pluginDir, id)

		// Canceled context while waiting for challenge.
		cctx, cancel := context.WithCancel(ctx(t))
		defer cancel()
		cancelDir := t.TempDir()
		a2, _ := newTestAgent(t, cancelDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})
		var cancelObserved, cancelReturned atomic.Bool
		res2, err := a2.AccountSignIn(cctx, id, "", func(chCtx context.Context, _ app.SignInChallenge) (string, error) {
			defer cancelReturned.Store(true)
			cancel()
			<-chCtx.Done()
			cancelObserved.Store(true)
			return "", chCtx.Err()
		})
		if err != nil || res2.GetSignedIn() || res2.GetProblem() != errSignInCanceled {
			t.Fatalf("cancel got %+v, %v", res2, err)
		}
		if !cancelObserved.Load() || !cancelReturned.Load() {
			t.Fatalf("challenge did not observe cancel and return on ctx cancel")
		}
		checkNoLoginStaging(t, cancelDir, id)
	})

	t.Run("re-login empty email, wrong email, and same email atomic replace", func(t *testing.T) {
		realHome := t.TempDir()
		pluginDir := t.TempDir()
		id := uri.NewID().String()
		acctHome := filepath.Join(pluginDir, "accounts", id, "home")
		tokPath := writeSyntheticToken(t, acctHome, "alice@example.com", "orig-token")
		// Seed native session and settings.json that must survive re-login.
		settingsDir := filepath.Dir(tokPath)
		nativeSess := filepath.Join(settingsDir, "conversations", "sess-1.json")
		if err := os.MkdirAll(filepath.Dir(nativeSess), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(nativeSess, []byte(`{"id":"sess-1"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		settingsFile := filepath.Join(settingsDir, "settings.json")
		if err := os.WriteFile(settingsFile, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}

		// 1) Empty expectedEmail must be refused.
		a, cfgPath := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{LoginEmail: "alice@example.com"})
		res, err := a.AccountSignIn(ctx(t), id, "", func(context.Context, app.SignInChallenge) (string, error) {
			t.Fatal("challenge must not run when expectedEmail is empty on re-login")
			return "", nil
		})
		if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInMissingEmail {
			t.Fatalf("empty expectedEmail: %+v, %v", res, err)
		}

		// 2) Wrong email must be refused and keep original token & native sessions.
		b, _ := json.Marshal(fakeCLIConfig{LoginEmail: "bob@example.com", TokenPayload: "bob-tok"})
		if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
		res, err = a.AccountSignIn(ctx(t), id, "alice@example.com", func(context.Context, app.SignInChallenge) (string, error) {
			return "code-bob", nil
		})
		if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInDifferentEmail {
			t.Fatalf("wrong email: %+v, %v", res, err)
		}
		if got, _ := os.ReadFile(tokPath); !strings.Contains(string(got), "orig-token") {
			t.Fatalf("original token clobbered: %q", got)
		}

		// 3) Same email (case-insensitive) atomically replaces token and keeps native sessions & settings.
		b, _ = json.Marshal(fakeCLIConfig{LoginEmail: "Alice@example.com", TokenPayload: "renewed-tok"})
		if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
			t.Fatal(err)
		}
		res, err = a.AccountSignIn(ctx(t), id, "alice@example.com", func(context.Context, app.SignInChallenge) (string, error) {
			return "code-alice", nil
		})
		if err != nil || !res.GetSignedIn() || res.GetAccount().GetEmail() != "Alice@example.com" {
			t.Fatalf("same-email re-login: %+v, %v", res, err)
		}
		if got, _ := os.ReadFile(tokPath); !strings.Contains(string(got), "renewed-tok") {
			t.Fatalf("token not replaced: %q", got)
		}
		if got, err := os.ReadFile(nativeSess); err != nil || string(got) != `{"id":"sess-1"}` {
			t.Fatalf("native session lost on re-login: %q, %v", got, err)
		}
		if got, err := os.ReadFile(settingsFile); err != nil || string(got) != `{}` {
			t.Fatalf("settings.json lost on re-login: %q, %v", got, err)
		}
	})
}

func TestMultiAccountConcurrencyIdleReapReattachAndPlan(t *testing.T) {
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	startLog := filepath.Join(t.TempDir(), "starts.log")

	idA := uri.NewID().String()
	idB := uri.NewID().String()
	homeA := filepath.Join(pluginDir, "accounts", idA, "home")
	homeB := filepath.Join(pluginDir, "accounts", idB, "home")

	// Seed distinct fakeacp session counters per HOME (real agy uses UUIDs) so
	// concurrent accounts produce distinct native session IDs and isolated state.
	for _, seed := range []struct {
		home string
		next int
	}{
		{realHome, 100},
		{homeA, 200},
		{homeB, 300},
	} {
		stateDir := filepath.Join(seed.home, ".fakeacp")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stateDir, "sessions.json"), []byte(`{"Sessions":{},"Next":`+string(rune('0'+seed.next/100))+`00}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{
		UsageByHome: map[string]float64{
			realHome: 0.90,
			homeA:    0.50,
			homeB:    0.20,
		},
	}, fakeStartLogEnv+"="+startLog, "VANDRA_FAKE_HOME_STATE=1")
	a.idleAfter = 80 * time.Millisecond

	// Run turns concurrently across default, acctA, and acctB.
	var wg sync.WaitGroup
	errs := make([]error, 3)
	providers := []*app.Provider{nil, accountProvider(idA), accountProvider(idB)}
	outs := []*output{{}, {}, {}}
	for i := range providers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = a.Turn(ctx(t), app.SessionRef{
				ID:       "s-" + string(rune('0'+i)),
				Cwd:      t.TempDir(),
				Provider: providers[i],
			}, app.Prompt{Text: "hello"}, outs[i])
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("turn %d failed: %v", i, err)
		}
		if outs[i].bound == "" {
			t.Fatalf("turn %d not bound", i)
		}
	}

	// All 3 transcripts live in the shared pluginDir ledger.
	files, err := a.Ledger(ctx(t))
	if err != nil || len(files) != 3 {
		t.Fatalf("ledger = %d files (%v), want 3", len(files), err)
	}

	// Verify each account ran with its own isolated HOME.
	starts := readStartCounts(t, startLog)
	if starts[realHome] != 1 || starts[homeA] != 1 || starts[homeB] != 1 {
		t.Fatalf("unexpected start counts after concurrent turns: %v", starts)
	}

	// Per-account plan limits read independently from each account's HOME.
	for _, tc := range []struct {
		name     string
		provider *app.Provider
		wantUsed float64
	}{
		{"default", nil, 0.10},
		{"acctA", accountProvider(idA), 0.50},
		{"acctB", accountProvider(idB), 0.80},
	} {
		wins, err := a.AccountPlanLimits(ctx(t), tc.provider, false)
		if err != nil || len(wins) != 1 {
			t.Fatalf("%s AccountPlanLimits = %v, %v", tc.name, wins, err)
		}
		if math.Abs(wins[0].GetUsedFraction()-tc.wantUsed) > 1e-6 {
			t.Fatalf("%s used = %v, want %v", tc.name, wins[0].GetUsedFraction(), tc.wantUsed)
		}
	}

	// The idle timer can fire well after idleAfter. Wait until StopIfIdle
	// has dropped the added accounts' processes without starting new ones.
	reap := ctx(t)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for _, rt := range a.allRuntimes() {
		if rt.id == "" {
			continue
		}
		for rt.acp.Initialized().ProtocolVersion != 0 {
			select {
			case <-tick.C:
			case <-reap.Done():
				t.Fatalf("account %s still running after idle: %v", rt.id, reap.Err())
			}
		}
	}

	// Trigger another turn on default and acctA: default keeps its existing process,
	// while acctA spawns a fresh process.
	if err := a.Turn(ctx(t), app.SessionRef{ID: "s-0", Native: outs[0].bound, Cwd: t.TempDir()}, app.Prompt{Text: "again"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "s-1", Native: outs[1].bound, Cwd: t.TempDir(), Provider: accountProvider(idA)}, app.Prompt{Text: "again"}, &output{}); err != nil {
		t.Fatal(err)
	}
	startsAfterIdle := readStartCounts(t, startLog)
	if startsAfterIdle[realHome] != 1 {
		t.Fatalf("default account was idle-reaped (starts=%d, want 1)", startsAfterIdle[realHome])
	}
	if startsAfterIdle[homeA] != 2 {
		t.Fatalf("added account A was not idle-reaped (starts=%d, want 2)", startsAfterIdle[homeA])
	}

	// StopResting closes idle processes across both default and added accounts.
	if err := a.StopResting(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "s-0", Native: outs[0].bound, Cwd: t.TempDir()}, app.Prompt{Text: "post-stop"}, &output{}); err != nil {
		t.Fatal(err)
	}
	startsAfterStop := readStartCounts(t, startLog)
	if startsAfterStop[realHome] != 2 {
		t.Fatalf("StopResting did not stop idle default process (starts=%d, want 2)", startsAfterStop[realHome])
	}

	// classifyTurnError distinguishes added-account OAuth expiry from default sign-out.
	rpcAuthErr := &acp.RPCError{Code: -32000, Message: "Authentication required"}
	addedErr := classifyTurnError(idA, rpcAuthErr)
	if !errors.Is(addedErr, app.ErrOAuthExpired) || errors.Is(addedErr, app.ErrSignedOut) {
		t.Fatalf("added account auth error = %v", addedErr)
	}
	defaultErr := classifyTurnError("", rpcAuthErr)
	if !errors.Is(defaultErr, app.ErrOAuthExpired) || !errors.Is(defaultErr, app.ErrSignedOut) {
		t.Fatalf("default account auth error = %v", defaultErr)
	}

	// Detach & Reattach on an added account using a real holder.
	holds := testHoldsDir(t)

	gate := filepath.Join(t.TempDir(), "gate")
	o := fakeOptions(t, googleTier)
	oJSON, _ := json.Marshal(o)
	holdDir := t.TempDir()
	holdEnv := []string{
		"HOME=" + realHome,
		"PATH=" + os.Getenv("PATH"),
		fakeEnv + "=" + string(oJSON),
	}
	before, err := New(ctx(t), Config{
		Path:   os.Args[0],
		Dir:    holdDir,
		Home:   filepath.Join(realHome, ".gemini", "antigravity-cli"),
		Env:    holdEnv,
		Holds:  holds,
		Holder: []string{os.Args[0], "agent-hold"},
	})
	if err != nil {
		t.Fatal(err)
	}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	acctRef := app.SessionRef{ID: "hold-1", Cwd: t.TempDir(), Provider: accountProvider(idA)}
	holdOut := &gateOutput{boundCh: make(chan string, 1), liveCh: make(chan struct{}, 1)}
	turnDone := make(chan error, 1)
	go func() {
		turnDone <- before.Turn(turnCtx, acctRef, app.Prompt{Text: "gate " + gate}, holdOut)
	}()
	var boundNative string
	select {
	case boundNative = <-holdOut.boundCh:
	case err := <-turnDone:
		t.Fatalf("held turn ended before binding: %v", err)
	case <-turnCtx.Done():
		t.Fatalf("waiting for held turn to bind: %v", turnCtx.Err())
	}
	select {
	case <-holdOut.liveCh:
	case err := <-turnDone:
		t.Fatalf("held turn ended before streaming: %v", err)
	case <-turnCtx.Done():
		t.Fatalf("waiting for held turn to stream: %v", turnCtx.Err())
	}
	detach(app.ErrDetached)
	if err := <-turnDone; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detached turn returned %v", err)
	}
	before.Detach()
	acctRef.Native = boundNative

	after, err := New(ctx(t), Config{
		Path:   os.Args[0],
		Dir:    holdDir,
		Home:   filepath.Join(realHome, ".gemini", "antigravity-cli"),
		Env:    holdEnv,
		Holds:  holds,
		Holder: []string{os.Args[0], "agent-hold"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer after.Close()

	// Reattaching a deleted account returns ErrNoTurn and never recreates its dir.
	deletedID := uri.NewID().String()
	if err := after.Reattach(ctx(t), app.SessionRef{ID: "gone", Native: "n1", Provider: accountProvider(deletedID)}, &output{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("reattach deleted account = %v, want ErrNoTurn", err)
	}
	if _, err := os.Lstat(filepath.Join(holdDir, "accounts", deletedID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reattach recreated deleted account dir: %v", err)
	}

	// Reattaching the real added account completes once the gate file is written.
	reDone := make(chan error, 1)
	reCtx := ctx(t)
	attached := make(chan struct{})
	out := &reattachOutput{signal: sync.OnceFunc(func() { close(attached) })}
	go func() { reDone <- after.Reattach(reCtx, acctRef, out) }()
	// The recorder calls Alive when the new output is attached.
	select {
	case <-attached:
	case err := <-reDone:
		t.Fatalf("reattach ended before attaching: %v", err)
	case <-reCtx.Done():
		t.Fatalf("waiting for reattach: %v", reCtx.Err())
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-reDone; err != nil {
		t.Fatalf("reattach added account failed: %v", err)
	}
}

func TestEverySessionRefMethodRoutesByProvider(t *testing.T) {
	sessionRefType := reflect.TypeFor[app.SessionRef]()
	agentType := reflect.TypeOf((*Agent)(nil))

	var found []string
	for i := range agentType.NumMethod() {
		m := agentType.Method(i)
		for j := 1; j < m.Type.NumIn(); j++ {
			if m.Type.In(j) == sessionRefType {
				found = append(found, m.Name)
				break
			}
		}
	}
	slices.Sort(found)
	want := []string{"Compact", "Reattach", "SetPermission", "Transcript", "Turn"}
	if !slices.Equal(found, want) {
		t.Fatalf("Agent methods taking app.SessionRef = %v, want %v; verify every new method routes by Provider", found, want)
	}

	realHome := t.TempDir()
	pluginDir := t.TempDir()
	startLog := filepath.Join(t.TempDir(), "route-starts.log")
	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{}, fakeStartLogEnv+"="+startLog)

	id := uri.NewID().String()
	ref := app.SessionRef{ID: "route-1", Cwd: t.TempDir(), Provider: accountProvider(id)}

	// 1) Turn
	out := &output{}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hello"}, out); err != nil {
		t.Fatalf("Turn: %v", err)
	}
	ref.Native = out.bound

	// 2) Transcript (must read shared file without starting default)
	if tr := a.Transcript(ref); tr.Path == "" {
		t.Fatal("Transcript returned empty path")
	}

	// 3) Compact
	if err := a.Compact(ctx(t), ref, &output{}); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	// 4) SetPermission (no turn running -> returns error, never touches default)
	_ = a.SetPermission(ctx(t), ref)

	// 5) Reattach (no held turn -> ErrNoTurn, never touches default)
	if err := a.Reattach(ctx(t), ref, &output{}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("Reattach = %v, want ErrNoTurn", err)
	}

	starts := readStartCounts(t, startLog)
	if starts[realHome] != 0 {
		t.Fatalf("default runtime was started %d times while calling SessionRef methods for an added account: %v", starts[realHome], starts)
	}
	acctHome := filepath.Join(pluginDir, "accounts", id, "home")
	if starts[acctHome] == 0 {
		t.Fatalf("added account runtime was never started: %v", starts)
	}
}

func readStartCounts(t *testing.T, path string) map[string]int {
	t.Helper()
	counts := map[string]int{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return counts
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		home, _, _ := strings.Cut(line, "\t")
		counts[home]++
	}
	return counts
}

type reattachOutput struct {
	output
	signal func()
}

func (o *reattachOutput) Alive() { o.signal() }

type gateOutput struct {
	output
	boundCh chan string
	liveCh  chan struct{}
}

func (o *gateOutput) Bind(native string) error {
	select {
	case o.boundCh <- native:
	default:
	}
	return nil
}

func (o *gateOutput) Live(app.Live) error {
	select {
	case o.liveCh <- struct{}{}:
	default:
	}
	return nil
}

func TestAccountOperationMutualExclusionAndHeldBusy(t *testing.T) {
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	id := uri.NewID().String()
	const email = "alice@example.com"
	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{LoginEmail: email},
		fakeLockDirEnv+"="+filepath.Join(pluginDir, "accounts", id))

	// 1) During sign-in: Turn, Compact, AccountDelete, AccountPlanLimits,
	// external AccountProbe, and a second AccountSignIn all return errAccountBusy.
	inChallenge := make(chan struct{})
	releaseChallenge := make(chan struct{})
	signInDone := make(chan error, 1)
	go func() {
		res, err := a.AccountSignIn(ctx(t), id, "", func(chCtx context.Context, _ app.SignInChallenge) (string, error) {
			close(inChallenge)
			select {
			case <-releaseChallenge:
				return "ok-code", nil
			case <-chCtx.Done():
				return "", chCtx.Err()
			}
		})
		if err == nil && !res.GetSignedIn() {
			err = errors.New(res.GetProblem())
		} else if err == nil && len(res.GetModels()) == 0 {
			err = errors.New("staging discovery returned no models")
		}
		signInDone <- err
	}()
	select {
	case <-inChallenge:
	case err := <-signInDone:
		t.Fatalf("sign-in ended before the challenge: %v", err)
	}

	if err := a.Turn(ctx(t), app.SessionRef{ID: "s1", Cwd: t.TempDir(), Provider: accountProvider(id)}, app.Prompt{Text: "hi"}, &output{}); !errors.Is(err, errAccountBusy) {
		t.Fatalf("Turn during sign-in = %v, want errAccountBusy", err)
	}
	if err := a.Compact(ctx(t), app.SessionRef{ID: "s1", Cwd: t.TempDir(), Provider: accountProvider(id)}, &output{}); !errors.Is(err, errAccountBusy) {
		t.Fatalf("Compact during sign-in = %v, want errAccountBusy", err)
	}
	if err := a.AccountDelete(ctx(t), id); !errors.Is(err, errAccountBusy) {
		t.Fatalf("AccountDelete during sign-in = %v, want errAccountBusy", err)
	}
	if _, err := a.AccountPlanLimits(ctx(t), accountProvider(id), false); !errors.Is(err, errAccountBusy) {
		t.Fatalf("AccountPlanLimits during sign-in = %v, want errAccountBusy", err)
	}
	if _, err := a.AccountProbe(ctx(t), id, false); !errors.Is(err, errAccountBusy) {
		t.Fatalf("external AccountProbe during sign-in = %v, want errAccountBusy", err)
	}
	if _, err := a.AccountSignIn(ctx(t), id, "", func(context.Context, app.SignInChallenge) (string, error) { return "", nil }); !errors.Is(err, errAccountBusy) {
		t.Fatalf("concurrent AccountSignIn = %v, want errAccountBusy", err)
	}

	// Releasing challenge lets sign-in finish and run its own internal probe cleanly.
	close(releaseChallenge)
	if err := <-signInDone; err != nil {
		t.Fatalf("AccountSignIn failed: %v", err)
	}

	// 2) While a turn is running on id: AccountDelete and AccountSignIn return
	// errAccountBusy and do NOT cancel the turn; SetPermission hits id itself
	// (never default).
	gate := filepath.Join(t.TempDir(), "turn-gate")
	out := &gateOutput{boundCh: make(chan string, 1), liveCh: make(chan struct{}, 1)}
	turnDone := make(chan error, 1)
	ref := app.SessionRef{ID: "busy-turn", Cwd: t.TempDir(), Provider: accountProvider(id)}
	go func() {
		turnDone <- a.Turn(ctx(t), ref, app.Prompt{Text: "gate " + gate}, out)
	}()
	native := <-out.boundCh
	<-out.liveCh

	peer, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{LoginEmail: email})
	wantBusy := func(writer *Agent) {
		t.Helper()
		// Shorter than the read lock timeout. Writers must fail immediately.
		caller, cancel := context.WithTimeout(ctx(t), 500*time.Millisecond)
		defer cancel()
		if _, err := writer.AccountSignIn(caller, id, email, fakeCode); !errors.Is(err, errAccountBusy) {
			t.Fatalf("sign-in during an account operation = %v, want busy", err)
		}
		if err := writer.AccountDelete(caller, id); !errors.Is(err, errAccountBusy) {
			t.Fatalf("delete during an account operation = %v, want busy", err)
		}
	}
	wantBusy(a)
	wantBusy(peer)
	// Active added account SetPermission succeeds on itself (not default).
	if err := a.SetPermission(ctx(t), app.SessionRef{ID: "busy-turn", Native: native, Permission: "plan", Provider: accountProvider(id)}); err != nil {
		t.Fatalf("SetPermission on active added account failed: %v", err)
	}

	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-turnDone; err != nil {
		t.Fatalf("running turn was disturbed: %v", err)
	}

	// Check contention inside the plan read, before the usage child starts.
	rt, err := a.existingRuntime(ref.Provider)
	if err != nil || rt == nil {
		t.Fatalf("missing runtime after turn: %v", err)
	}
	rt.plan.Skip = func() bool {
		wantBusy(peer)
		return false
	}
	if windows, err := a.AccountPlanLimits(ctx(t), ref.Provider, false); err != nil || len(windows) == 0 {
		t.Fatalf("usage failed: %v", err)
	}
	// The idle ACP process must not keep the account locked.
	if res, err := peer.AccountSignIn(ctx(t), id, email, fakeCode); err != nil || !res.GetSignedIn() {
		t.Fatalf("sign-in after account operations = %v, %s", err, res.GetProblem())
	}
	if err := peer.AccountDelete(ctx(t), id); err != nil {
		t.Fatalf("delete after account operations = %v", err)
	}
	if err := a.AccountDelete(ctx(t), id); err != nil {
		t.Fatalf("delete after another plugin removed the account = %v", err)
	}
	if rt, err := a.existingRuntime(ref.Provider); err != nil || rt != nil {
		t.Fatal("kept a runtime for the deleted account")
	}

	// 3) Detached holder left after restart (BEFORE Reattach): AccountDelete and
	// AccountSignIn must see HasHeldTurn, return errAccountBusy, and NOT kill it.
	holds := testHoldsDir(t)

	holdGate := filepath.Join(t.TempDir(), "hold-gate")
	oJSON, _ := json.Marshal(fakeOptions(t, googleTier))
	holdDir := t.TempDir()
	holdEnv := []string{"HOME=" + realHome, "PATH=" + os.Getenv("PATH"), fakeEnv + "=" + string(oJSON)}
	before, err := New(ctx(t), Config{
		Path: os.Args[0], Dir: holdDir, Home: filepath.Join(realHome, ".gemini", "antigravity-cli"),
		Env: holdEnv, Holds: holds, Holder: []string{os.Args[0], "agent-hold"},
	})
	if err != nil {
		t.Fatal(err)
	}
	turnCtx, detach := context.WithCancelCause(ctx(t))
	hOut := &gateOutput{boundCh: make(chan string, 1), liveCh: make(chan struct{}, 1)}
	hRef := app.SessionRef{ID: "held-1", Cwd: t.TempDir(), Provider: accountProvider(id)}
	hDone := make(chan error, 1)
	go func() { hDone <- before.Turn(turnCtx, hRef, app.Prompt{Text: "gate " + holdGate}, hOut) }()
	hRef.Native = <-hOut.boundCh
	<-hOut.liveCh
	detach(app.ErrDetached)
	if err := <-hDone; !errors.Is(err, app.ErrDetached) {
		t.Fatalf("detach turn = %v", err)
	}
	before.Detach()

	after, err := New(ctx(t), Config{
		Path: os.Args[0], Dir: holdDir, Home: filepath.Join(realHome, ".gemini", "antigravity-cli"),
		Env: holdEnv, Holds: holds, Holder: []string{os.Args[0], "agent-hold"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer after.Close()

	if err := after.AccountDelete(ctx(t), id); !errors.Is(err, errAccountBusy) {
		t.Fatalf("AccountDelete on unadopted held turn = %v, want errAccountBusy", err)
	}
	if _, err := after.AccountSignIn(ctx(t), id, "alice@example.com", func(context.Context, app.SignInChallenge) (string, error) { return "", nil }); !errors.Is(err, errAccountBusy) {
		t.Fatalf("AccountSignIn on unadopted held turn = %v, want errAccountBusy", err)
	}
	// Holder must still be alive so Reattach completes cleanly.
	reDone := make(chan error, 1)
	go func() { reDone <- after.Reattach(ctx(t), hRef, &output{}) }()
	if err := os.WriteFile(holdGate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-reDone; err != nil {
		t.Fatalf("Reattach after busy checks failed: %v", err)
	}
}

func TestConcurrentReadersShareOneRuntime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _ := newTestAgent(t, t.TempDir(), t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{})
		id := uri.NewID().String()
		release := make(chan struct{})
		var starts atomic.Int32
		a.onBeforeInit = func(string) {
			starts.Add(1)
			<-release
		}
		caller := ctx(t)
		results := make(chan *accountRuntime, 2)
		for range 2 {
			go func() {
				rt, lock, err := a.runtimeFor(caller, id, true)
				defer releaseAccount(lock)
				if err != nil {
					t.Errorf("runtime lookup failed: %v", err)
				}
				results <- rt
			}()
		}
		synctest.Wait()
		close(release)
		first, second := <-results, <-results
		if first == nil || first != second || starts.Load() != 1 {
			t.Fatalf("concurrent readers did not share one runtime, got %d initializations", starts.Load())
		}
	})
}

func TestDeleteInterleavedWithRuntimeInitAndDetachWithSignIn(t *testing.T) {
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	id := uri.NewID().String()
	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})

	a.onBeforeInit = func(id string) {
		if err := a.AccountDelete(ctx(t), id); !errors.Is(err, errAccountBusy) {
			t.Fatalf("delete during initialization = %v, want busy", err)
		}
	}
	_, lock, err := a.runtimeFor(ctx(t), id, true)
	if err != nil {
		t.Fatal(err)
	}
	releaseAccount(lock)
	a.onBeforeDeleteRemove = func(id string) {
		if _, _, err := a.runtimeFor(ctx(t), id, true); !errors.Is(err, errAccountBusy) {
			t.Fatalf("runtime lookup during removal = %v, want busy", err)
		}
	}
	if err := a.AccountDelete(ctx(t), id); err != nil {
		t.Fatal(err)
	}
	if rt, err := a.existingRuntime(accountProvider(id)); err != nil || rt != nil {
		t.Fatal("runtime was reinserted into a deleted account")
	}

	// Detach sets closed, cancels active sign-in, and waits for challenge + subprocess cleanup.
	a2, _ := newTestAgent(t, t.TempDir(), realHome, fakeOptions(t, googleTier), fakeCLIConfig{HangBeforeCode: true})
	id2 := uri.NewID().String()
	chStarted := make(chan struct{})
	var chCanceled, chReturned atomic.Bool
	siDone := make(chan *apppb.PluginAccountSignInResult, 1)
	go func() {
		res, _ := a2.AccountSignIn(ctx(t), id2, "", func(chCtx context.Context, _ app.SignInChallenge) (string, error) {
			close(chStarted)
			defer chReturned.Store(true)
			<-chCtx.Done()
			chCanceled.Store(true)
			return "", chCtx.Err()
		})
		siDone <- res
	}()
	<-chStarted

	// Concurrent turn on another account racing with Detach must not race under -race.
	turnDone := make(chan struct{})
	go func() {
		defer close(turnDone)
		_ = a2.Turn(ctx(t), app.SessionRef{ID: "race", Cwd: t.TempDir(), Provider: accountProvider(uri.NewID().String())}, app.Prompt{Text: "hi"}, &output{})
	}()
	a2.Detach()
	if !chCanceled.Load() || !chReturned.Load() {
		t.Fatalf("Detach returned before sign-in challenge canceled and exited: canceled=%v returned=%v", chCanceled.Load(), chReturned.Load())
	}
	<-siDone
	<-turnDone
	if _, _, err := a2.runtimeFor(ctx(t), uri.NewID().String(), true); err == nil {
		t.Fatal("runtimeFor succeeded after Detach")
	}
}

func TestAccountDiscoverySurvivesStopRestingAndAllowsTurns(t *testing.T) {
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	gateFile := filepath.Join(t.TempDir(), "discover-gate")
	o := fakeOptions(t, googleTier)
	o.GateModel = map[string]string{"gemini-b": gateFile}

	id := uri.NewID().String()
	const email = "probe@example.com"
	writeSyntheticToken(t, filepath.Join(pluginDir, "accounts", id, "home"), email, "synthetic")
	a, _ := newTestAgent(t, pluginDir, realHome, o, fakeCLIConfig{})

	probeCtx, cancel := context.WithCancel(ctx(t))
	defer cancel()
	discDone := make(chan error, 1)
	go func() {
		probe, err := a.AccountProbe(probeCtx, id, true)
		if err == nil && (probe.GetAccount().GetEmail() != email || len(probe.GetModels()) == 0) {
			err = errors.New("probe did not return the signed-in account and its models")
		}
		discDone <- err
	}()

	// fakeacp saves the chosen model before it waits on the gate. Busy
	// alone could still mean the process is starting.
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
waitForGate:
	for {
		select {
		case err := <-discDone:
			t.Fatalf("probe finished before reaching the model gate: %v", err)
		case <-probeCtx.Done():
			t.Fatal("probe never reached the model gate")
		case <-tick.C:
			var kept struct {
				Sessions map[string]struct{ Model string }
			}
			b, err := os.ReadFile(filepath.Join(o.Dir, "sessions.json"))
			if err == nil && json.Unmarshal(b, &kept) == nil {
				for _, session := range kept.Sessions {
					if session.Model == "gemini-b" {
						break waitForGate
					}
				}
			}
		}
	}

	if err := a.StopResting(ctx(t)); err != nil {
		t.Fatal(err)
	}
	ref := app.SessionRef{ID: "turn", Cwd: t.TempDir(), Model: "gemini-a", Provider: accountProvider(id)}
	out := &output{}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hello"}, out); err != nil || out.account.GetEmail() != email {
		t.Fatalf("turn on the probing account failed: %v", err)
	}
	select {
	case err := <-discDone:
		t.Fatalf("probe finished before releasing the model gate: %v", err)
	default:
	}
	if err := os.WriteFile(gateFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-discDone; err != nil {
		t.Fatalf("account discovery failed: %v", err)
	}
}

func TestRecordingOwnershipPreventsCrossAccountReadsAndResumes(t *testing.T) {
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})

	idA := uri.NewID().String()
	idB := uri.NewID().String()
	outA := &output{}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "sA", Cwd: t.TempDir(), Provider: accountProvider(idA)}, app.Prompt{Text: "secret-for-A"}, outA); err != nil {
		t.Fatal(err)
	}
	nativeA := outA.bound

	// Transcript reads by native regardless of Provider (the Node's transcriptRef
	// omits Provider and sessions may carry PriorNatives from an earlier account).
	for _, p := range []*app.Provider{nil, accountProvider(idA), accountProvider(idB)} {
		if tr := a.Transcript(app.SessionRef{ID: "sA", Native: nativeA, Provider: p}); tr.Path == "" {
			t.Fatalf("Transcript could not read A's recording with provider %v", p)
		}
	}

	// Default ("") and account B MUST still be refused for Turn, Compact, and Reattach on A's recording.
	for _, wrong := range []*app.Provider{nil, accountProvider(idB)} {
		ref := app.SessionRef{ID: "cross", Native: nativeA, Cwd: t.TempDir(), Provider: wrong}
		if err := a.Turn(ctx(t), ref, app.Prompt{Text: "steal"}, &output{}); err == nil {
			t.Fatalf("Turn resumed A's recording under %v", wrong)
		}
		if err := a.Compact(ctx(t), ref, &output{}); err == nil {
			t.Fatalf("Compact ran on A's recording under %v", wrong)
		}
		if err := a.Reattach(ctx(t), ref, &output{}); !errors.Is(err, app.ErrNoTurn) {
			t.Fatalf("Reattach on A's recording under %v = %v, want ErrNoTurn", wrong, err)
		}
	}

	// Legacy recording without an account field belongs to default ("") for execution,
	// while Transcript still resolves its recording file by native id.
	legacyNative := "legacy-default-session"
	legacyPath := filepath.Join(pluginDir, "transcripts", legacyNative+".jsonl")
	if err := os.WriteFile(legacyPath, []byte(`{"id":"1","kind":"user","text":"legacy"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if tr := a.Transcript(app.SessionRef{ID: "leg", Native: legacyNative}); tr.Path == "" {
		t.Fatal("default login could not read legacy recording")
	}
	if tr := a.Transcript(app.SessionRef{ID: "leg", Native: legacyNative, Provider: accountProvider(idA)}); tr.Path == "" {
		t.Fatal("Transcript could not read legacy recording by native id")
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "leg", Native: legacyNative, Cwd: t.TempDir(), Provider: accountProvider(idA)}, app.Prompt{Text: "steal"}, &output{}); err == nil {
		t.Fatal("added account resumed legacy default recording in Turn")
	}
}

func TestSignInURLANSIPunctuationStatusParsingAndClearEmailOnSignOut(t *testing.T) {
	// ANSI-colored URL with trailing punctuation parses cleanly.
	raw := "Open:\n\x1b[36mhttps://accounts.google.com/o/oauth2/v2/auth?x=1&y=2.\x1b[0m\n"
	gotURL, prob := readSignInURL(strings.NewReader(raw))
	if prob != "" || gotURL != "https://accounts.google.com/o/oauth2/v2/auth?x=1&y=2" {
		t.Fatalf("readSignInURL = (%q, %q)", gotURL, prob)
	}

	// parseStatusOutput handles emails both with and without "(Google OAuth)" suffix.
	for _, tc := range []struct {
		out   string
		email string
	}{
		{"Signed in as alice@example.com (Google OAuth).\n", "alice@example.com"},
		{"Signed in as bob@example.com.\n", "bob@example.com"},
		{"Signed in as carol@example.com\n", "carol@example.com"},
	} {
		email, ok := parseStatusOutput([]byte(tc.out))
		if !ok || email != tc.email {
			t.Errorf("parseStatusOutput(%q) = (%q, %v), want (%q, true)", tc.out, email, ok, tc.email)
		}
	}

	// Probe clears cached email when the account becomes signed out.
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	id := uri.NewID().String()
	acctHome := filepath.Join(pluginDir, "accounts", id, "home")
	tokPath := writeSyntheticToken(t, acctHome, "alice@example.com", "tok")
	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})

	res1, err := a.AccountProbe(ctx(t), id, false)
	if err != nil || res1.GetSignedOut() || res1.GetAccount().GetEmail() != "alice@example.com" {
		t.Fatalf("initial probe = %+v, %v", res1, err)
	}
	for _, name := range tokenNames {
		if err := os.Remove(filepath.Join(filepath.Dir(tokPath), name)); err != nil {
			t.Fatal(err)
		}
	}
	res2, err := a.AccountProbe(ctx(t), id, false)
	if err != nil || !res2.GetSignedOut() {
		t.Fatalf("signed-out probe = %+v, %v", res2, err)
	}
	a.mu.Lock()
	rt := a.accounts[id]
	a.mu.Unlock()
	rt.mu.Lock()
	cached := rt.email
	rt.mu.Unlock()
	if cached != "" {
		t.Fatalf("cached email was not cleared on sign-out: %q", cached)
	}
}

func TestReLoginPostSwapRollback(t *testing.T) {
	dir, id := t.TempDir(), uri.NewID().String()
	home := filepath.Join(dir, "accounts", id, "home")
	const email = "same@example.com"
	path := writeSyntheticToken(t, home, email, "previous")
	backup := filepath.Join(filepath.Dir(path), previousTokens, oauthTokenFile)
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{
		LoginEmail:           email,
		TokenPayload:         "replacement",
		FailStatusForHome:    home,
		FailStatusForPayload: "replacement",
	})
	checkRollback := func(caller context.Context, want string) {
		t.Helper()
		res, err := a.AccountSignIn(caller, id, email, fakeCode)
		if err != nil || res.GetSignedIn() || res.GetProblem() != want {
			t.Fatalf("post-swap failure = %+v, %v, want %q", res, err, want)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != string(old) {
			t.Fatal("rollback lost the previous credential")
		}
		requireAbsent(t, filepath.Dir(backup))
		if probe, err := a.AccountProbe(ctx(t), id, false); err != nil || probe.GetAccount().GetEmail() != email {
			t.Fatalf("previous login unusable after rollback: %+v, %v", probe, err)
		}
	}
	checkRollback(ctx(t), errSignInFailed)

	cancelCtx, cancel := context.WithCancel(ctx(t))
	defer cancel()
	a.onAfterTokenSwap = func(context.Context, string) error {
		if tokenInfo(t, backup).Mode().Perm() != 0o600 {
			t.Fatal("backup credentials must be private")
		}
		cancel()
		return context.Canceled
	}
	checkRollback(cancelCtx, errSignInCanceled)

	deadline := signInDeadline{ctx(t), make(chan struct{})}
	a.onAfterTokenSwap = func(ctx context.Context, _ string) error {
		close(deadline.done)
		<-ctx.Done()
		return ctx.Err()
	}
	checkRollback(deadline, errSignInTimeout)

	a.onAfterTokenSwap = func(context.Context, string) error {
		if err := os.Remove(backup); err != nil {
			t.Fatal(err)
		}
		return errors.New("simulated post-swap failure")
	}
	res, err := a.AccountSignIn(ctx(t), id, email, fakeCode)
	if err != nil || res.GetSignedIn() || res.GetProblem() != errSignInRollbackFailed {
		t.Fatalf("missing backup = %+v, %v", res, err)
	}
}

func TestRecoverLegacyLogin(t *testing.T) {
	pluginDir, id, realHome := t.TempDir(), uri.NewID().String(), t.TempDir()
	tokPath := writeSyntheticToken(t, filepath.Join(pluginDir, "accounts", id, "home"), "same@example.com", "previous")
	prevPath := tokPath + ".prev"
	if err := os.Rename(tokPath, prevPath); err != nil {
		t.Fatal(err)
	}
	oldBytes, err := os.ReadFile(prevPath)
	if err != nil {
		t.Fatal(err)
	}
	newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})
	gotBytes, err := os.ReadFile(tokPath)
	if err != nil || string(gotBytes) != string(oldBytes) {
		t.Fatalf("startup recovery (missing token) got %q (%v), want %q", string(gotBytes), err, string(oldBytes))
	}
	// Crash after writing new token but before removing .prev -> rolls back to .prev.
	if err := os.WriteFile(prevPath, oldBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokPath, []byte(`{"email":"same@example.com","payload":"uncommitted"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})
	gotBytes, err = os.ReadFile(tokPath)
	if err != nil || string(gotBytes) != string(oldBytes) {
		t.Fatalf("startup recovery (uncommitted swap) got %q (%v), want %q", string(gotBytes), err, string(oldBytes))
	}

	// AccountDelete removes leftover .prev along with the account directory.
	if err := os.WriteFile(prevPath, oldBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountDelete(ctx(t), id); err != nil {
		t.Fatalf("AccountDelete failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(pluginDir, "accounts", id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("account directory still exists after delete: %v", err)
	}
}

func TestPeerSignInRetiresIdleACP(t *testing.T) {
	dir, home, id := t.TempDir(), t.TempDir(), uri.NewID().String()
	const email = "same@example.com"
	acctHome := filepath.Join(dir, "accounts", id, "home")
	writeSyntheticToken(t, acctHome, email, "old")
	starts := filepath.Join(t.TempDir(), "starts")
	holds := testHoldsDir(t)
	a, _ := newTestAgent(t, dir, home, fakeOptions(t, googleTier), fakeCLIConfig{}, fakeStartLogEnv+"="+starts)
	peer, _ := newTestAgent(t, dir, home, fakeOptions(t, googleTier), fakeCLIConfig{LoginEmail: email})
	// Shipped plugin generations share the same per-account holder socket.
	a.cfg.Holds, peer.cfg.Holds = holds, holds
	turn := func(session string) {
		t.Helper()
		ref := app.SessionRef{ID: session, Cwd: dir, Provider: accountProvider(id)}
		if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hello"}, &output{}); err != nil {
			t.Fatal(err)
		}
	}
	turn("before")
	if res, err := peer.AccountSignIn(ctx(t), id, email, fakeCode); err != nil || !res.GetSignedIn() {
		t.Fatalf("peer sign-in: %v, %s", err, res.GetProblem())
	}
	turn("after")
	if readStartCounts(t, starts)[acctHome] != 2 {
		t.Fatal("reused the previous login's ACP process")
	}
}

func TestAccountSignInAcrossPluginGenerations(t *testing.T) {
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	id := uri.NewID().String()
	acctHome := filepath.Join(pluginDir, "accounts", id, "home")
	tokPath := writeSyntheticToken(t, acctHome, "same@example.com", "old-token")
	prevPath := filepath.Join(filepath.Dir(tokPath), previousTokens, oauthTokenFile)

	googleTier := json.RawMessage(`{"id":"g1-pro-tier","name":"Google AI Pro"}`)
	a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{
		LoginEmail:   "same@example.com",
		TokenPayload: "new-token",
	})

	// A new generation starts while the old one still needs its backup.
	var other *Agent
	a.onAfterTokenSwap = func(ctx context.Context, _ string) error {
		other, _ = newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})
		if dirs, err := filepath.Glob(filepath.Join(filepath.Dir(acctHome), ".login-*")); err != nil || len(dirs) != 1 {
			t.Fatal("startup removed the active staging HOME")
		}
		if probe, err := other.AccountProbe(ctx, id, false); !errors.Is(err, errAccountBusy) || probe != nil {
			t.Fatalf("probe during install = %+v, %v, want busy", probe, err)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := other.runtimeFor(canceled, id, true); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled runtime wait = %v", err)
		}
		if err := other.AccountDelete(ctx, id); !errors.Is(err, errAccountBusy) {
			t.Fatalf("delete during install = %v, want busy", err)
		}
		return nil
	}

	res, err := a.AccountSignIn(ctx(t), id, "same@example.com", func(context.Context, app.SignInChallenge) (string, error) {
		return "synthetic-code", nil
	})
	if err != nil {
		t.Fatalf("AccountSignIn transport error: %v", err)
	}
	if !res.GetSignedIn() {
		t.Fatalf("AccountSignIn failed: %+v", res)
	}
	if probe, err := other.AccountProbe(ctx(t), id, false); err != nil || probe.GetAccount().GetEmail() != "same@example.com" {
		t.Fatalf("probe after commit = %+v, %v", probe, err)
	}
	got, err := os.ReadFile(tokPath)
	if err != nil || !strings.Contains(string(got), "new-token") {
		t.Fatalf("new token was reverted or missing: %q (%v)", string(got), err)
	}
	if _, err := os.Lstat(prevPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup file still present after successful sign-in: %v", err)
	}

	// Sub-case: if the backup unexpectedly disappears and the token on disk is NOT the
	// newly swapped one, AccountSignIn must fail instead of returning SignedIn: true.
	a2, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{
		LoginEmail:   "same@example.com",
		TokenPayload: "new-token-2",
	})
	a2.onAfterTokenSwap = func(_ context.Context, gotID string) error {
		if gotID != id {
			return nil
		}
		// Simulate an external revert: backup renamed back over tokPath.
		return os.Rename(prevPath, tokPath)
	}
	res2, err := a2.AccountSignIn(ctx(t), id, "same@example.com", func(context.Context, app.SignInChallenge) (string, error) {
		return "synthetic-code-2", nil
	})
	if err != nil {
		t.Fatalf("AccountSignIn transport error: %v", err)
	}
	if res2.GetSignedIn() {
		t.Fatalf("AccountSignIn reported SignedIn=true despite missing backup and reverted token: %+v", res2)
	}
}

func TestAccountModelReadsDoNotStartAProcess(t *testing.T) {
	log := filepath.Join(t.TempDir(), "starts.log")
	a, _ := newTestAgent(t, t.TempDir(), t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{}, fakeStartLogEnv+"="+log)
	id := uri.NewID().String()
	s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Provider: accountProvider(id)}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "one"}, &output{}); err != nil {
		t.Fatal(err)
	}
	if err := a.StopResting(ctx(t)); err != nil {
		t.Fatal(err)
	}
	before := readStartCounts(t, log)
	if list, err := a.AccountModels(ctx(t), id); err != nil || len(list) != 3 || list[2].Id != "gemini-b" {
		t.Fatalf("learned catalog: %v %v", list, err)
	}
	if list, err := a.AccountModels(ctx(t), uri.NewID().String()); err != nil || len(list) != 0 {
		t.Fatalf("another account: %v %v", list, err)
	}
	if list, err := a.Models(ctx(t)); err != nil || len(list) != 1 {
		t.Fatalf("default login: %v %v", list, err)
	}
	if after := readStartCounts(t, log); len(before) != 1 || !reflect.DeepEqual(before, after) {
		t.Fatalf("process starts before %v, after %v", before, after)
	}
}

func TestIdleReapConcurrencyAndColdProbe(t *testing.T) {
	t.Run("turn start wins over firing idle reap", func(t *testing.T) {
		realHome := t.TempDir()
		pluginDir := t.TempDir()
		startLog := filepath.Join(t.TempDir(), "starts.log")
		id := uri.NewID().String()
		acctHome := filepath.Join(pluginDir, "accounts", id, "home")

		a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{}, fakeStartLogEnv+"="+startLog)
		a.idleAfter = time.Nanosecond

		reapEntered := make(chan struct{})
		releaseReap := make(chan struct{})
		reapDone := make(chan struct{})
		turnEntered := make(chan struct{})
		releaseTurn := make(chan struct{})
		var turn2Active atomic.Bool
		var reapOnce, afterOnce, turnOnce sync.Once
		a.onBeforeIdleReap = func(got string) {
			if got == id {
				reapOnce.Do(func() {
					close(reapEntered)
					<-releaseReap
				})
			}
		}
		a.onAfterIdleReap = func(got string) {
			if got == id {
				afterOnce.Do(func() { close(reapDone) })
			}
		}
		a.onBeforeTurnACP = func(got string) {
			if got == id && turn2Active.Load() {
				turnOnce.Do(func() {
					close(turnEntered)
					<-releaseTurn
				})
			}
		}

		cwd := t.TempDir()
		out1 := &output{}
		if err := a.Turn(ctx(t), app.SessionRef{ID: "s1", Cwd: cwd, Provider: accountProvider(id)}, app.Prompt{Text: "first"}, out1); err != nil {
			t.Fatalf("first turn: %v", err)
		}
		<-reapEntered

		turn2Active.Store(true)
		turn2Err := make(chan error, 1)
		go func() {
			turn2Err <- a.Turn(ctx(t), app.SessionRef{ID: "s1", Native: out1.bound, Cwd: cwd, Provider: accountProvider(id)}, app.Prompt{Text: "second"}, &output{})
		}()
		<-turnEntered

		// Let the already-fired idle reaper run while Turn 2 is past enterRuntime
		// and about to enter rt.acp.Turn. It must NOT close the process.
		close(releaseReap)
		<-reapDone

		rt, err := a.existingRuntime(accountProvider(id))
		if err != nil || rt == nil || !rt.acp.Running() {
			t.Fatalf("idle reap closed process while Turn 2 was starting: rt=%v err=%v", rt, err)
		}

		close(releaseTurn)
		if err := <-turn2Err; err != nil {
			t.Fatalf("second turn: %v", err)
		}
		if starts := readStartCounts(t, startLog); starts[acctHome] != 1 {
			t.Fatalf("added account restarted during concurrent idle reap: starts=%v, want 1", starts)
		}
	})

	t.Run("plan read holds off idle reap then reaps and resumes", func(t *testing.T) {
		realHome := t.TempDir()
		pluginDir := t.TempDir()
		startLog := filepath.Join(t.TempDir(), "starts.log")
		id := uri.NewID().String()
		acctHome := filepath.Join(pluginDir, "accounts", id, "home")

		a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{
			UsageByHome: map[string]float64{acctHome: 0.40},
		}, fakeStartLogEnv+"="+startLog)
		a.idleAfter = time.Nanosecond

		reap1Entered := make(chan struct{})
		releaseReap1 := make(chan struct{})
		reap1Done := make(chan struct{})
		reap2Done := make(chan struct{})
		planEntered := make(chan struct{})
		releasePlan := make(chan struct{})
		var reapSeq, afterSeq atomic.Int32
		var planOnce sync.Once
		a.onBeforeIdleReap = func(got string) {
			if got == id && reapSeq.Add(1) == 1 {
				close(reap1Entered)
				<-releaseReap1
			}
		}
		a.onAfterIdleReap = func(got string) {
			if got == id {
				switch afterSeq.Add(1) {
				case 1:
					close(reap1Done)
				case 2:
					close(reap2Done)
				}
			}
		}
		a.onBeforePlanRead = func(got string) {
			if got == id {
				planOnce.Do(func() {
					close(planEntered)
					<-releasePlan
				})
			}
		}

		cwd := t.TempDir()
		out1 := &output{}
		if err := a.Turn(ctx(t), app.SessionRef{ID: "s1", Cwd: cwd, Provider: accountProvider(id)}, app.Prompt{Text: "first"}, out1); err != nil {
			t.Fatalf("first turn: %v", err)
		}
		<-reap1Entered

		planErr := make(chan error, 1)
		go func() {
			_, err := a.AccountPlanLimits(ctx(t), accountProvider(id), false)
			planErr <- err
		}()
		<-planEntered

		close(releaseReap1)
		<-reap1Done

		rt, err := a.existingRuntime(accountProvider(id))
		if err != nil || rt == nil || !rt.acp.Running() {
			t.Fatalf("idle reap closed process during AccountPlanLimits: rt=%v err=%v", rt, err)
		}

		close(releasePlan)
		if err := <-planErr; err != nil {
			t.Fatalf("AccountPlanLimits: %v", err)
		}
		<-reap2Done
		if rt.acp.Running() {
			t.Fatal("process was not idle-reaped after AccountPlanLimits finished")
		}

		// Next turn restarts agy acp and resumes the original session.
		if err := a.Turn(ctx(t), app.SessionRef{ID: "s1", Native: out1.bound, Cwd: cwd, Provider: accountProvider(id)}, app.Prompt{Text: "resume"}, &output{}); err != nil {
			t.Fatalf("resume turn after idle reap: %v", err)
		}
		if starts := readStartCounts(t, startLog); starts[acctHome] != 2 {
			t.Fatalf("expected 2 starts across idle reap and resume: %v", starts)
		}
	})

	t.Run("sign-in holds off idle reap and cancel rearms", func(t *testing.T) {
		realHome := t.TempDir()
		pluginDir := t.TempDir()
		id := uri.NewID().String()
		acctHome := filepath.Join(pluginDir, "accounts", id, "home")
		writeSyntheticToken(t, acctHome, "alice@example.com", "existing-tok")

		a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{
			LoginEmail: "alice@example.com",
		})
		a.idleAfter = time.Nanosecond

		reap1Entered := make(chan struct{})
		releaseReap1 := make(chan struct{})
		reap1Done := make(chan struct{})
		reap2Done := make(chan struct{})
		var reapSeq, afterSeq atomic.Int32
		a.onBeforeIdleReap = func(got string) {
			if got == id && reapSeq.Add(1) == 1 {
				close(reap1Entered)
				<-releaseReap1
			}
		}
		a.onAfterIdleReap = func(got string) {
			if got == id {
				switch afterSeq.Add(1) {
				case 1:
					close(reap1Done)
				case 2:
					close(reap2Done)
				}
			}
		}

		if err := a.Turn(ctx(t), app.SessionRef{ID: "s1", Cwd: t.TempDir(), Provider: accountProvider(id)}, app.Prompt{Text: "first"}, &output{}); err != nil {
			t.Fatalf("first turn: %v", err)
		}
		<-reap1Entered

		inChallenge := make(chan struct{})
		releaseChallenge := make(chan struct{})
		signInDone := make(chan *apppb.PluginAccountSignInResult, 1)
		go func() {
			res, _ := a.AccountSignIn(ctx(t), id, "alice@example.com", func(context.Context, app.SignInChallenge) (string, error) {
				close(inChallenge)
				<-releaseChallenge
				return "", errors.New("canceled")
			})
			signInDone <- res
		}()
		<-inChallenge

		close(releaseReap1)
		<-reap1Done

		rt, err := a.existingRuntime(accountProvider(id))
		if err != nil || rt == nil || !rt.acp.Running() {
			t.Fatalf("idle reap closed process during AccountSignIn: rt=%v err=%v", rt, err)
		}

		close(releaseChallenge)
		if res := <-signInDone; res.GetSignedIn() {
			t.Fatalf("canceled sign-in unexpectedly succeeded: %+v", res)
		}
		<-reap2Done
		if rt.acp.Running() {
			t.Fatal("process was not idle-reaped after canceled AccountSignIn")
		}
	})

	t.Run("cold discovery probe stops process while warm and default stay running", func(t *testing.T) {
		realHome := t.TempDir()
		pluginDir := t.TempDir()
		idCold := uri.NewID().String()
		idWarm := uri.NewID().String()
		writeSyntheticToken(t, filepath.Join(pluginDir, "accounts", idCold, "home"), "cold@example.com", "cold-tok")
		writeSyntheticToken(t, filepath.Join(pluginDir, "accounts", idWarm, "home"), "warm@example.com", "warm-tok")

		a, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{})
		a.idleAfter = time.Hour

		if err := a.Turn(ctx(t), app.SessionRef{ID: "def", Cwd: t.TempDir()}, app.Prompt{Text: "hello"}, &output{}); err != nil {
			t.Fatalf("default turn: %v", err)
		}
		if err := a.Turn(ctx(t), app.SessionRef{ID: "warm", Cwd: t.TempDir(), Provider: accountProvider(idWarm)}, app.Prompt{Text: "hello"}, &output{}); err != nil {
			t.Fatalf("warm turn: %v", err)
		}

		resCold, err := a.AccountProbe(ctx(t), idCold, true)
		if err != nil || resCold.GetSignedOut() || len(resCold.GetModels()) == 0 {
			t.Fatalf("cold AccountProbe = (%+v, %v)", resCold, err)
		}
		rtCold, err := a.existingRuntime(accountProvider(idCold))
		if err != nil || rtCold == nil || rtCold.acp.Running() {
			t.Fatalf("cold discovery probe left agy acp process running: rt=%v err=%v", rtCold, err)
		}

		resWarm, err := a.AccountProbe(ctx(t), idWarm, true)
		if err != nil || resWarm.GetSignedOut() {
			t.Fatalf("warm AccountProbe = (%+v, %v)", resWarm, err)
		}
		rtWarm, err := a.existingRuntime(accountProvider(idWarm))
		if err != nil || rtWarm == nil || !rtWarm.acp.Running() {
			t.Fatalf("warm account probe unexpectedly closed warm process: rt=%v err=%v", rtWarm, err)
		}
		if !a.defaultRT.acp.Running() {
			t.Fatal("default login process was unexpectedly closed")
		}
	})
}
