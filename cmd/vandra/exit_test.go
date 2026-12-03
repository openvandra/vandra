package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

func TestExitSignInLeavesCredentialsToTheNativeCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", filepath.Join(dir, ".codex"))
	for _, agent := range []string{"claude", "codex"} {
		own := filepath.Join(dir, "."+agent)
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
		info, err := os.Stat(filepath.Join(dir, "."+agent, "credential-sentinel"))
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

func TestExitProviderRejectsUnboundedKeysWithoutChangingThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic-key")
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
