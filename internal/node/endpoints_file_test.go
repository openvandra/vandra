package node

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeEndpoint(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"https://node.test", "wss://node.test/ws"},
		{"https://node.test:7443/", "wss://node.test:7443/ws"},
		{"http://node.test:7878", "ws://node.test:7878/ws"},
		{"http://[fd00::1]:7878/", "ws://[fd00::1]:7878/ws"},
		{"ws://node.test/custom", "ws://node.test/custom"},
		{"wss://node.test/ws", "wss://node.test/ws"},
		{"ws://" + "node.test/" + strings.Repeat("a", 113), "ws://" + "node.test/" + strings.Repeat("a", 113)},
	} {
		got, err := NormalizeEndpoint(tc.input)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeEndpoint(%q) = %q, %v", tc.input, got, err)
		}
	}
	for _, input := range []string{"ws://node.test/ws?query", "ws://node.test/ws#fragment", "ws://user@node.test/ws", "ws://UPPER.test/ws", "ws://bad_name.test/ws", "ws://node.test:0/ws", "ws://node.test:080/ws", "ws://node.test:65536/ws", "ws://192.168.001.1/ws", "ws://[fe80::1%25test0]/ws", "ws://[FD00:0:0::1]/ws", "ws://node.test/a%20b", "", "ws://", "ws://:80", "ftp://node.test", "https://node.test/path", "http://node.test/?q=x", "https://node.test/#fragment", "http://user@node.test/", "ws://node.test/a b", "ws://node.test/é", "ws://node.test/\x7f", "ws://node.test/\n", "ws://[broken", "ws://" + "node.test/" + strings.Repeat("a", 114), "https://" + strings.Repeat("a", 113)} {
		if _, err := NormalizeEndpoint(input); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestEndpointsFile(t *testing.T) {
	dir := t.TempDir()
	if endpoints, err := Endpoints(dir); err != nil || len(endpoints) != 0 {
		t.Fatalf("missing: %v %v", endpoints, err)
	}
	if err := AddEndpoint(dir, "https://node.test/"); err != nil {
		t.Fatal(err)
	}
	if err := AddEndpoint(dir, "wss://node.test/ws"); err == nil {
		t.Fatal("duplicate accepted")
	}
	if got, err := Endpoints(dir); err != nil || !slices.Equal(got, []string{"wss://node.test/ws"}) {
		t.Fatalf("stored: %v %v", got, err)
	}
	if err := RemoveEndpoint(dir, "https://node.test"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveEndpoint(dir, "https://node.test"); err == nil {
		t.Fatal("missing removal accepted")
	}
	info, err := os.Stat(filepath.Join(dir, "endpoints.json"))
	if err != nil || !privateMode(info.Mode()) {
		t.Fatalf("file permissions: %v %v", info, err)
	}
}

func TestEndpointsFileRejectsInvalidSettings(t *testing.T) {
	for _, contents := range []string{
		"{", strings.Repeat(" ", maxEndpointsFile+1),
		`{"endpoints":["ftp://node.test"]}`,
		`{"endpoints":["ws://node.test/ws?query"]}`,
		`{"endpoints":["https://node.test/","wss://node.test/ws"]}`,
		`{"endpoints":["ws://a","ws://b","ws://c","ws://d","ws://e","ws://f","ws://g"]}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "endpoints.json"), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Endpoints(dir); err == nil {
			t.Fatalf("accepted settings: %q", contents)
		}
	}
}
