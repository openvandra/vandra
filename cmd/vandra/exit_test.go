package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

func TestExitSignInLeavesCredentialsToTheNativeCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("standalone Exit hosting is not supported on Windows")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", filepath.Join(dir, "exit-codex"))
	for _, agent := range []string{"claude", "codex"} {
		own := filepath.Join(dir, "."+agent)
		if agent == "codex" {
			own = os.Getenv("CODEX_HOME")
		}
		if err := os.MkdirAll(own, 0o700); err != nil {
			t.Fatal(err)
		}
		// A command receiving the terminal checks the credential sentinel itself.
		if err := os.WriteFile(filepath.Join(own, "credential-sentinel"), []byte("synthetic credential"), 0o000); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\nprintf '%s\\n' \"$*\"\n"
		if err := os.WriteFile(filepath.Join(dir, agent), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	for agent, want := range map[string]string{"claude": "auth login", "codex": "login --device-auth"} {
		out, err := os.CreateTemp(dir, "terminal-*")
		if err != nil {
			t.Fatal(err)
		}
		if err = exitSignIn(agent, os.Stdin, out, out); err != nil {
			t.Fatal(err)
		}
		_ = out.Close()
		b, err := os.ReadFile(out.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(b)) != want {
			t.Fatalf("native command: %q", b)
		}
		own := filepath.Join(dir, "."+agent)
		if agent == "codex" {
			own = os.Getenv("CODEX_HOME")
		}
		info, err := os.Stat(filepath.Join(own, "credential-sentinel"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0 {
			t.Fatal("credential permissions changed")
		}
	}
	if err := exitSignIn("other", os.Stdin, os.Stdout, os.Stderr); err == nil {
		t.Fatal("unknown agent accepted")
	}
}

func privateExitDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestExitProviderRejectsUnboundedKeysWithoutChangingThem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("standalone Exit hosting is not supported on Windows")
	}
	path := filepath.Join(privateExitDir(t), "synthetic-key")
	e := &exitEngines{providers: []exitProvider{{Agent: "codex", Provider: bridge.Provider{ID: "synthetic", SecretFile: path}}}}
	if err := os.WriteFile(path, []byte("synthetic-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := e.Resolve(context.Background(), "codex", "synthetic"); err != nil || p.SecretFile != path {
		t.Fatalf("key file unavailable: %v", err)
	}
	if err := os.WriteFile(path, make([]byte, (8<<10)+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Resolve(context.Background(), "codex", "synthetic"); err == nil {
		t.Fatal("oversized key accepted")
	}
	if info, err := os.Stat(path); err != nil || info.Size() != (8<<10)+1 {
		t.Fatal("key file was changed")
	}
}

func TestExitProviderConfigurationNeverLendsBridges(t *testing.T) {
	endpoint := exitProvider{Agent: "codex", Provider: bridge.Provider{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Synthetic", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, BaseURL: "https://model.invalid/v1", Dialect: "openai.responses", SecretFile: "/synthetic/key"}}
	if !validExitProvider(endpoint) {
		t.Fatal("endpoint refused")
	}
	account := exitProvider{Agent: "claude", Provider: bridge.Provider{ID: endpoint.Provider.ID, Name: "Synthetic account", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, SecretFile: "/synthetic/token"}}
	if !validExitProvider(account) {
		t.Fatal("Claude account refused")
	}
	account.Agent = "codex"
	if validExitProvider(account) {
		t.Fatal("Claude account offered to Codex")
	}
	endpoint.Provider.Kind = apppb.ProviderKind_PROVIDER_KIND_BRIDGE
	if validExitProvider(endpoint) {
		t.Fatal("bridge lent onward")
	}
}

func TestExitProviderFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("standalone Exit hosting is not supported on Windows")
	}
	for _, test := range []struct {
		name         string
		secret       bool
		mode, parent os.FileMode
		allow        bool
	}{
		{"private secret", true, 0o600, 0o700, true},
		{"readable descriptor", false, 0o644, 0o755, true},
		{"group readable secret", true, 0o640, 0o700, false},
		{"world readable secret", true, 0o604, 0o700, false},
		{"group writable descriptor", false, 0o664, 0o700, false},
		{"world writable descriptor", false, 0o646, 0o700, false},
		{"group writable directory", false, 0o600, 0o770, false},
		{"world writable directory", true, 0o600, 0o702, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "provider")
			if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, test.mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, test.parent); err != nil {
				t.Fatal(err)
			}
			f, err := openExitProviderFile(path, test.secret)
			if f != nil {
				_ = f.Close()
			}
			if (err == nil) != test.allow {
				t.Fatalf("allowed=%v: %v", test.allow, err)
			}
			info, _ := os.Stat(path)
			if info.Mode().Perm() != test.mode {
				t.Fatal("file permissions changed")
			}
			if err != nil && !strings.Contains(err.Error(), path) {
				t.Fatal("error omitted path")
			}
		})
	}
	t.Run("not regular", func(t *testing.T) {
		if f, err := openExitProviderFile(t.TempDir(), false); err == nil {
			_ = f.Close()
			t.Fatal("directory accepted")
		}
	})
	t.Run("other owner", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "provider")
		if err := os.WriteFile(path, []byte("synthetic"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, os.Getuid()+1, -1); err != nil {
			t.Skip("cannot create a file owned by another uid")
		}
		if f, err := openExitProviderFile(path, false); err == nil {
			_ = f.Close()
			t.Fatal("other owner accepted")
		}
	})
}

func TestExitProviderDeletionRefusesNextResolve(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix fixture permissions")
	}
	path := filepath.Join(privateExitDir(t), "providers.json")
	e := &exitEngines{providers: []exitProvider{{Agent: "claude", Provider: bridge.Provider{ID: "deleted"}}}}
	if err := os.WriteFile(path, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := e.reload(path); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Resolve(context.Background(), "claude", "deleted"); err == nil {
		t.Fatal("deleted provider still serves turns")
	}
}
