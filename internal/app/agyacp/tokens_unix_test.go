//go:build linux || darwin

package agyacp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/uri"
)

func fakeCode(context.Context, app.SignInChallenge) (string, error) {
	return "synthetic", nil
}

func requireAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent, got %v", filepath.Base(path), err)
	}
}

func TestMacFileStorage(t *testing.T) {
	dir, home, id := t.TempDir(), t.TempDir(), uri.NewID().String()
	writeSyntheticToken(t, home, "default@example.com", "default")
	a, _ := newTestAgent(t, dir, home, fakeOptions(t, googleTier), fakeCLIConfig{
		UnifiedStorage: true, LoginEmail: "added@example.com",
	}, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=0")
	a.wrapOS = "darwin"
	initial := slices.Clone(a.cfg.Env)
	emptyHome := t.TempDir()
	if failure := a.runSignInProcess(ctx(t), emptyHome, append(slices.Clone(initial), "HOME="+emptyHome), fakeCode); failure != nil {
		t.Fatal("expected an apparently successful login without a default keychain")
	}
	for _, name := range tokenNames {
		requireAbsent(t, filepath.Join(emptyHome, ".gemini", "antigravity-cli", name))
	}
	res, err := a.AccountSignIn(ctx(t), id, "", fakeCode)
	if err != nil || !res.GetSignedIn() || res.GetAccount().GetEmail() != "added@example.com" || len(res.GetModels()) == 0 {
		t.Fatalf("isolated login or discovery failed: %v, %s", err, res.GetProblem())
	}
	acctDir := filepath.Join(dir, "accounts", id)
	acctHome := filepath.Join(acctDir, "home")
	settings := filepath.Join(acctHome, ".gemini", "antigravity-cli")
	file := filepath.Join(settings, unifiedTokenFile)
	if fi, err := os.Lstat(file); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatal("expected a private unified credential")
	}
	requireAbsent(t, filepath.Join(settings, oauthTokenFile))
	requireAbsent(t, filepath.Join(settings, unifiedTokenFile+"-session"))
	if !slices.Equal(initial, a.defaultStatusEnv()) {
		t.Fatal("default login environment changed")
	}
	if got, ok, err := a.runStatus(ctx(t), dir, a.defaultStatusEnv()); err != nil || !ok || got != "default@example.com" {
		t.Fatal("default login no longer works")
	}

	// Without the switch, the same agy cannot see a unified-only login.
	unforced := append(slices.Clone(initial), "HOME="+acctHome)
	if _, ok, err := a.runStatus(ctx(t), acctDir, unforced); err != nil || ok {
		t.Fatalf("unforced status = %v, %v", ok, err)
	}
	if probe, err := a.AccountProbe(ctx(t), id, true); err != nil || probe.GetSignedOut() || len(probe.GetModels()) == 0 {
		t.Fatalf("probe did not discover isolated models: %v", err)
	}
	for _, provider := range []*app.Provider{nil, accountProvider(id)} {
		if wins, err := a.AccountPlanLimits(ctx(t), provider, false); err != nil || len(wins) != 1 {
			t.Fatalf("usage failed: %v", err)
		}
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "added", Cwd: t.TempDir(), Provider: accountProvider(id)}, app.Prompt{Text: "hello"}, &output{}); err != nil {
		t.Fatalf("isolated turn: %v", err)
	}
	if err := a.DiscoverModels(ctx(t)); err != nil {
		t.Fatalf("default discovery: %v", err)
	}
}

func TestDualFileRenewal(t *testing.T) {
	dir, id := t.TempDir(), uri.NewID().String()
	acctDir := filepath.Join(dir, "accounts", id)
	home := filepath.Join(acctDir, "home")
	legacy := writeSyntheticToken(t, home, "added@example.com", "initial")
	unified := legacy + "-unified"
	initial, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unified, initial, 0o600); err != nil {
		t.Fatal(err)
	}
	a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{UnifiedStorage: true})
	unforced := append(slices.Clone(a.cfg.Env), "HOME="+home)
	check := func(want string) {
		t.Helper()
		probe, err := a.AccountProbe(ctx(t), id, true)
		if err != nil || probe.GetAccount().GetEmail() != want || len(probe.GetModels()) == 0 {
			t.Fatalf("forced status or discovery failed: %v", err)
		}
		if got, ok, err := a.runStatus(ctx(t), acctDir, unforced); err != nil || !ok || got != want {
			t.Fatalf("legacy reader saw %q, want %q", got, want)
		}
	}
	check("added@example.com")
	if err := a.Turn(ctx(t), app.SessionRef{ID: "dual", Cwd: t.TempDir(), Provider: accountProvider(id)}, app.Prompt{Text: "hello"}, &output{}); err != nil {
		t.Fatal(err)
	}

	// Distinguishable synthetic identities let status reveal which file
	// was read, without depending on how the reader stores its tokens.
	for i, renewal := range []struct{ path, email string }{
		{legacy, "first@example.com"},
		{unified, "second@example.com"},
		{legacy, "third@example.com"},
	} {
		replacement := renewal.path + ".new"
		if err := os.WriteFile(replacement, []byte(`{"email":"`+renewal.email+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Now().Add(time.Duration(i+1) * time.Minute)
		if err := os.Chtimes(replacement, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, renewal.path); err != nil {
			t.Fatal(err)
		}
		check(renewal.email)
	}
	if err := os.Remove(unified); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unified, []byte(`{"email":"tie@example.com"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 0)
	for _, path := range []string{legacy, unified} {
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	check("tie@example.com")
	if err := a.AccountDelete(ctx(t), id); err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, acctDir)
}

func TestReLoginAcrossFileNames(t *testing.T) {
	for _, tc := range []struct {
		name    string
		old     []string
		unified bool
		fail    bool
	}{
		{"legacy to unified", []string{oauthTokenFile}, true, false},
		{"unified to legacy", []string{unifiedTokenFile}, false, false},
		{"both to unified", []string{oauthTokenFile, unifiedTokenFile}, true, false},
		{"restore unified", []string{unifiedTokenFile}, false, true},
		{"restore both", []string{oauthTokenFile, unifiedTokenFile}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, id := t.TempDir(), uri.NewID().String()
			home := filepath.Join(dir, "accounts", id, "home")
			settings := filepath.Join(home, ".gemini", "antigravity-cli")
			if err := os.MkdirAll(settings, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, name := range tc.old {
				if err := os.WriteFile(filepath.Join(settings, name), []byte("previous-"+name), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := fakeCLIConfig{UnifiedStorage: tc.unified, LoginEmail: "same@example.com", TokenPayload: "renewed"}
			if tc.fail {
				cfg.FailStatusForHome = home
			}
			a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), cfg)
			if res, err := a.AccountSignIn(ctx(t), id, "", fakeCode); err != nil || res.GetProblem() != errSignInMissingEmail {
				t.Fatal("missing expected email did not block replacement")
			}
			var swapped bool
			a.onAfterTokenSwap = func(context.Context, string) error {
				swapped = true
				return nil
			}
			res, err := a.AccountSignIn(ctx(t), id, cfg.LoginEmail, fakeCode)
			if err != nil || !swapped || res.GetSignedIn() == tc.fail {
				t.Fatalf("unexpected sign-in result: %v, %s", err, res.GetProblem())
			}
			for _, name := range tokenNames {
				path := filepath.Join(settings, name)
				switch {
				case tc.fail && slices.Contains(tc.old, name):
					if b, err := os.ReadFile(path); err != nil || string(b) != "previous-"+name {
						t.Fatalf("did not restore %s", name)
					}
				case !tc.fail && (name == unifiedTokenFile) == tc.unified:
					if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "renewed") {
						t.Fatalf("did not install %s", name)
					}
				default:
					requireAbsent(t, path)
				}
			}
			requireAbsent(t, filepath.Join(settings, previousTokens))
			requireAbsent(t, filepath.Join(settings, discardedTokens))
			checkNoLoginStaging(t, dir, id)
		})
	}
}

func TestRecoverInterruptedLogin(t *testing.T) {
	for _, tc := range []struct {
		name, backup      string
		live, saved, want []string
	}{
		{"partial backup", movingTokens, []string{oauthTokenFile}, []string{unifiedTokenFile}, []string{oauthTokenFile, unifiedTokenFile}},
		{"before install", previousTokens, nil, []string{unifiedTokenFile}, []string{unifiedTokenFile}},
		{"after install", previousTokens, []string{oauthTokenFile}, []string{unifiedTokenFile}, []string{unifiedTokenFile}},
		{"both", previousTokens, []string{unifiedTokenFile}, []string{unifiedTokenFile, oauthTokenFile}, []string{unifiedTokenFile, oauthTokenFile}},
		{"first login", previousTokens, []string{unifiedTokenFile}, nil, nil},
		{"after commit", discardedTokens, []string{unifiedTokenFile}, []string{oauthTokenFile}, []string{unifiedTokenFile}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, id := t.TempDir(), uri.NewID().String()
			settings := filepath.Join(dir, "accounts", id, "home", ".gemini", "antigravity-cli")
			backup := filepath.Join(settings, tc.backup)
			if err := os.MkdirAll(backup, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, name := range tc.live {
				value := "replacement"
				if tc.backup == movingTokens {
					value = "old-" + name
				}
				if err := os.WriteFile(filepath.Join(settings, name), []byte(value), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range tc.saved {
				if err := os.WriteFile(filepath.Join(backup, name), []byte("old-"+name), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{})
			a.recoverAllAccountTokens()
			for _, name := range tokenNames {
				path := filepath.Join(settings, name)
				if !slices.Contains(tc.want, name) {
					requireAbsent(t, path)
					continue
				}
				want := "old-" + name
				if tc.backup == discardedTokens {
					want = "replacement"
				}
				if b, err := os.ReadFile(path); err != nil || string(b) != want {
					t.Fatalf("failed to restore %s", name)
				}
			}
			requireAbsent(t, backup)
		})
	}
}

func TestProbeRejectsUnsafeOrEmptyCredentials(t *testing.T) {
	dir, id := t.TempDir(), uri.NewID().String()
	home := filepath.Join(dir, "accounts", id, "home")
	legacy := writeSyntheticToken(t, home, "added@example.com", "initial")
	a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{})
	unified := legacy + "-unified"
	if err := os.Symlink(legacy, unified); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AccountProbe(ctx(t), id, false); err == nil {
		t.Fatal("accepted a symlink beside a valid credential")
	}
	if res, err := a.AccountSignIn(ctx(t), id, "added@example.com", fakeCode); err != nil || res.GetProblem() != errSignInFailed {
		t.Fatal("accepted a symlink on re-login")
	}
	for _, path := range []string{unified, legacy} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(unified+"-session", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if probe, err := a.AccountProbe(ctx(t), id, false); err != nil || !probe.GetSignedOut() {
		t.Fatal("empty session sidecar counted as a login")
	}
}

func TestRecoverStagingBeforeInstall(t *testing.T) {
	dir, id := t.TempDir(), uri.NewID().String()
	base := filepath.Join(dir, "accounts", id)
	abandoned := filepath.Join(base, ".login-"+strings.Repeat("a", 32))
	writeSyntheticToken(t, filepath.Join(abandoned, "home"), "added@example.com", "unused")
	other := filepath.Join(base, ".login-history")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{})
	requireAbsent(t, abandoned)
	if _, err := os.Stat(other); err != nil {
		t.Fatal("removed an unrelated directory")
	}
}
