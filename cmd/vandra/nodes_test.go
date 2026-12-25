package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/node"
)

func TestPrintNodes(t *testing.T) {
	var out bytes.Buffer
	err := printNodes(&out, []node.NodeOwner{
		{SigningKey: strings.Repeat("ab", 32), Name: "Alpha", Endpoints: []string{"wss://alpha.example.test/ws"}, Path: "direct", RTTMs: 3},
		{SigningKey: strings.Repeat("cd", 32), Name: "Beta"},
		{SigningKey: strings.Repeat("ef", 32), Name: "Gamma", Path: "relayed", Via: "relay.example.test:443", RTTMs: 48},
		{SigningKey: strings.Repeat("12", 32), Name: "Delta", Path: "forwarded", Via: "abababababab", RTTMs: 12},
		{SigningKey: strings.Repeat("34", 32), Name: "Epsilon", Path: "direct"},
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	want := []string{
		"KEY NAME ENDPOINTS STATUS",
		"abababababab Alpha wss://alpha.example.test/ws online · 3 ms",
		"cdcdcdcdcdcd Beta",
		"efefefefefef Gamma relayed via relay.example.test:443 · 48 ms",
		"121212121212 Delta forwarded via abababababab · 12 ms",
		"343434343434 Epsilon online",
	}
	if len(lines) != len(want) {
		t.Fatalf("nodes: %q", out.String())
	}
	for i, line := range lines {
		if got := strings.Join(strings.Fields(line), " "); got != want[i] {
			t.Errorf("row %d = %q, want %q", i, got, want[i])
		}
	}
}

func TestNodesArguments(t *testing.T) {
	for _, args := range [][]string{{"extra"}, {"remove"}, {"remove", "abcd", "ef01"}} {
		if err := runNodes(args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("nodes %v: %v", args, err)
		}
	}
}

func TestJoinArguments(t *testing.T) {
	for _, args := range [][]string{{"one", "two"}} {
		if err := runJoin(args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("join %v: %v", args, err)
		}
	}
}
