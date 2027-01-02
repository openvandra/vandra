package main

import (
	"flag"
	"strings"
	"testing"
)

func TestParseNodeProviderPluginFlags(t *testing.T) {
	// Single provider/1 plugin with loopback proxy addr succeeds.
	cmd, err := parseNode([]string{
		"--provider-plugin", "example=/usr/local/bin/provider-plugin",
		"--provider-proxy-addr", "127.0.0.1:0",
	}, flag.ContinueOnError)
	if err != nil {
		t.Fatalf("valid --provider-plugin failed: %v", err)
	}
	if cmd.providerPlugin == nil || cmd.providerPlugin.ID != "example" || len(cmd.providerPlugin.Argv) != 1 || cmd.providerPlugin.Argv[0] != "/usr/local/bin/provider-plugin" {
		t.Fatalf("unexpected providerPlugin: %+v", cmd.providerPlugin)
	}

	// Exclusive provider_plane slot rejects a second --provider-plugin.
	if _, err := parseNode([]string{
		"--provider-plugin", "first=/bin/a",
		"--provider-plugin", "second=/bin/b",
	}, flag.ContinueOnError); err == nil || !strings.Contains(err.Error(), "at most one --provider-plugin") {
		t.Fatalf("second --provider-plugin err = %v, want exclusive slot rejection", err)
	}

	// Witness mode rejects --provider-plugin and --provider-proxy-addr.
	if _, err := parseNode([]string{
		"--witness",
		"--provider-plugin", "first=/bin/a",
	}, flag.ContinueOnError); err == nil {
		t.Fatal("expected --witness + --provider-plugin to be rejected")
	}

	// Non-loopback or invalid --provider-proxy-addr is rejected.
	if _, err := parseNode([]string{
		"--provider-plugin", "first=/bin/a",
		"--provider-proxy-addr", "0.0.0.0:3425",
	}, flag.ContinueOnError); err == nil {
		t.Fatal("expected non-loopback --provider-proxy-addr to be rejected")
	}
}
