//go:build linux || darwin

package agyacp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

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

func tokenInfo(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("expected a regular file at %s: %v", filepath.Base(path), err)
	}
	return fi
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
	legacy := filepath.Join(settings, oauthTokenFile)
	if fi := tokenInfo(t, file); fi.Mode().Perm() != 0o600 || !os.SameFile(fi, tokenInfo(t, legacy)) {
		t.Fatal("expected both names to share one private credential")
	}
	requireAbsent(t, filepath.Join(settings, unifiedTokenFile+"-session"))
	if !slices.Equal(initial, a.defaultStatusEnv()) {
		t.Fatal("default login environment changed")
	}
	if got, ok, err := a.runStatus(ctx(t), dir, a.defaultStatusEnv()); err != nil || !ok || got != "default@example.com" {
		t.Fatal("default login no longer works")
	}

	// Without the switch, the same agy cannot see a unified-only login.
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	unforced := append(slices.Clone(initial), "HOME="+acctHome)
	if _, ok, err := a.runStatus(ctx(t), acctDir, unforced); err != nil || ok {
		t.Fatalf("unforced status = %v, %v", ok, err)
	}
	if got, ok, err := a.runStatus(ctx(t), acctDir, a.accountEnv(acctHome, "")); err != nil || !ok || got != "added@example.com" {
		t.Fatal("forced status missed the unified credential")
	}
	// A working legacy alias would mask a missing switch on usage or ACP.
	if err := os.WriteFile(legacy, nil, 0o600); err != nil {
		t.Fatal(err)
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

func TestSingleCredentialAfterVersionChange(t *testing.T) {
	for _, source := range tokenNames {
		t.Run(source, func(t *testing.T) {
			dir, id := t.TempDir(), uri.NewID().String()
			home := filepath.Join(dir, "accounts", id, "home")
			legacy := writeSyntheticToken(t, home, "added@example.com", "initial")
			unified := legacy + "-unified"
			before := tokenInfo(t, legacy)
			if source == unifiedTokenFile {
				if err := os.Rename(legacy, unified); err != nil {
					t.Fatal(err)
				}
			}
			a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{UnifiedStorage: source == oauthTokenFile})
			probe, err := a.AccountProbe(ctx(t), id, true)
			if err != nil || probe.GetAccount().GetEmail() != "added@example.com" || len(probe.GetModels()) == 0 {
				t.Fatalf("new reader missed the existing login: %v", err)
			}
			if !os.SameFile(before, tokenInfo(t, legacy)) || !os.SameFile(before, tokenInfo(t, unified)) {
				t.Fatal("expected both names to refer to the original credential")
			}
		})
	}
}

func TestPreserveIndependentCredentials(t *testing.T) {
	dir, id := t.TempDir(), uri.NewID().String()
	acctDir := filepath.Join(dir, "accounts", id)
	home := filepath.Join(acctDir, "home")
	legacy := writeSyntheticToken(t, home, "legacy@example.com", "initial")
	unified := legacy + "-unified"
	old := tokenInfo(t, legacy)
	initial, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	requireAbsent(t, unified)
	// agy wins the race between observing a missing name and linking it.
	const renewal = `{"email":"unified@example.com"}`
	if err := os.WriteFile(unified, []byte(renewal), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := tokenInfo(t, unified)
	if err := linkToken(filepath.Dir(legacy), oauthTokenFile); err != nil {
		t.Fatal(err)
	}
	a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{UnifiedStorage: true})
	probe, err := a.AccountProbe(ctx(t), id, true)
	if err != nil || probe.GetAccount().GetEmail() != "unified@example.com" || len(probe.GetModels()) == 0 {
		t.Fatalf("forced status or discovery failed: %v", err)
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "dual", Cwd: t.TempDir(), Provider: accountProvider(id)}, app.Prompt{Text: "hello"}, &output{}); err != nil {
		t.Fatal(err)
	}
	unforced := append(slices.Clone(a.cfg.Env), "HOME="+home)
	if got, ok, err := a.runStatus(ctx(t), acctDir, unforced); err != nil || !ok || got != "legacy@example.com" {
		t.Fatal("legacy reader lost its credential")
	}
	unchanged := func(path string, info os.FileInfo, want string) {
		t.Helper()
		if b, err := os.ReadFile(path); err != nil || string(b) != want || !os.SameFile(info, tokenInfo(t, path)) {
			t.Fatalf("existing credential %s changed", info.Name())
		}
	}
	unchanged(legacy, old, string(initial))
	unchanged(unified, fresh, renewal)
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
		{"restore legacy", []string{oauthTokenFile}, true, true},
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
			previous := func(name string) string {
				return `{"email":"same@example.com","payload":"previous-` + name + `"}`
			}
			for _, name := range tc.old {
				if err := os.WriteFile(filepath.Join(settings, name), []byte(previous(name)), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := fakeCLIConfig{UnifiedStorage: tc.unified, LoginEmail: "same@example.com", TokenPayload: "renewed"}
			if tc.fail {
				cfg.FailStatusForHome = home
				cfg.FailStatusForPayload = cfg.TokenPayload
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
					if b, err := os.ReadFile(path); err != nil || string(b) != previous(name) {
						t.Fatalf("did not restore %s", name)
					}
				case !tc.fail:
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
			if tc.fail {
				if probe, err := a.AccountProbe(ctx(t), id, false); err != nil || probe.GetAccount().GetEmail() != cfg.LoginEmail {
					t.Fatalf("restored login unreadable after rollback: %v", err)
				}
			}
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

func TestReaderRecoversInterruptedLogin(t *testing.T) {
	dir, id := t.TempDir(), uri.NewID().String()
	a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{UnifiedStorage: true})

	// The writer crashed after this reader's startup scan.
	base := filepath.Join(dir, "accounts", id)
	home := filepath.Join(base, "home")
	path := writeSyntheticToken(t, home, "previous@example.com", "previous")
	backup := filepath.Join(filepath.Dir(path), previousTokens)
	if err := os.Mkdir(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(backup, oauthTokenFile)); err != nil {
		t.Fatal(err)
	}
	writeSyntheticToken(t, home, "uncommitted@example.com", "uncommitted")

	peer, err := tryAccountLock(base, syscall.LOCK_SH)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.AccountProbe(ctx(t), id, false)
	_ = peer.Close()
	if !errors.Is(err, errAccountBusy) {
		t.Fatalf("recovery with another reader present = %v, want busy", err)
	}
	tokenInfo(t, filepath.Join(backup, oauthTokenFile))
	probe, err := a.AccountProbe(ctx(t), id, false)
	if err != nil || probe.GetAccount().GetEmail() != "previous@example.com" {
		t.Fatalf("reader missed the restored login: %+v, %v", probe, err)
	}
	requireAbsent(t, backup)
}

func TestProbeRejectsUnsafeOrEmptyCredentials(t *testing.T) {
	dir, id := t.TempDir(), uri.NewID().String()
	home := filepath.Join(dir, "accounts", id, "home")
	legacy := writeSyntheticToken(t, home, "added@example.com", "initial")
	a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{ForceSignedInEmail: "added@example.com"})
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
	for _, path := range []string{unified + "-session", unified, legacy} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if probe, err := a.AccountProbe(ctx(t), id, false); err != nil || !probe.GetSignedOut() {
			t.Fatalf("empty %s counted as a login", filepath.Base(path))
		}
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
	a, _ := newTestAgent(t, dir, t.TempDir(), fakeOptions(t, googleTier), fakeCLIConfig{})
	requireAbsent(t, abandoned)
	writeSyntheticToken(t, filepath.Join(abandoned, "home"), "added@example.com", "unused")
	if probe, err := a.AccountProbe(ctx(t), id, false); err != nil || !probe.GetSignedOut() {
		t.Fatalf("probe after abandoned staging = %+v, %v", probe, err)
	}
	requireAbsent(t, abandoned)
	if _, err := os.Stat(other); err != nil {
		t.Fatal("removed an unrelated directory")
	}
}
