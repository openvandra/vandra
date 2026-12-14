package node

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLocalCallsUseTheMachinesDevice(t *testing.T) {
	dir := shortDir(t)
	start(t, dir)
	if _, err := Call(dir, "api.catalogue", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Call(dir, "network.rename", []byte("{\n \"name\":\"Synthetic\"\n}")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"provider.stamps", "agent.list", "terminal.view", "token-hashes", "no.such.method"} {
		if _, err := Call(dir, name, nil); err == nil {
			t.Errorf("device called %s", name)
		}
	}
	if _, err := Call(dir, "network.rename", []byte(`{"unknown":"private"}`)); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("invalid request: %v", err)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	path := filepath.Join(dir, controlName)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(path, 0600) }()
	if _, err := Call(dir, "tokens", nil); err == nil {
		t.Fatal("called through an inaccessible socket")
	}
}

func TestLocalCallLimits(t *testing.T) {
	for _, line := range []string{"tokens []", "tokens {", "tokens " + strings.Repeat(" ", maxCallBody) + "{}", "missing"} {
		var out bytes.Buffer
		serveLocalCall(t.Context(), &out, line, func(context.Context, string, []byte) ([]byte, error) {
			t.Fatal("dispatched invalid request")
			return nil, nil
		})
		if !strings.HasPrefix(out.String(), "error:") {
			t.Fatal("missing refusal")
		}
	}
	dir := shortDir(t)
	start(t, dir)
	if _, err := Call(dir, "tokens\n", nil); err == nil {
		t.Fatal("accepted a newline")
	}
	if _, err := Call(dir, "tokens", []byte("{}"+strings.Repeat(" ", maxCallBody))); err == nil {
		t.Fatal("accepted oversized request")
	}
	rows, err := Call(dir, "tokens", nil)
	if err != nil || !json.Valid(rows) {
		t.Fatalf("read collection: %v", err)
	}
}

func TestCLIDeviceName(t *testing.T) {
	for machine, want := range map[string]string{
		strings.Repeat("界", 40):      strings.Repeat("界", 16) + " (command line)",
		"  a\t\u200b\u2028\u2029b  ": "ab (command line)",
		" \x00\u200b ":               "Command line",
	} {
		if got := cliDeviceName(machine); got != want {
			t.Errorf("name = %q, want %q", got, want)
		}
	}
}

func TestLocalCallPairsAgainAfterRevocation(t *testing.T) {
	dir := shortDir(t)
	start(t, dir)
	if _, err := Call(dir, "api.catalogue", nil); err != nil {
		t.Fatal(err)
	}
	before := deviceList(t, dir)
	if len(before) != 1 {
		t.Fatalf("got %d devices", len(before))
	}
	if _, err := Ask(dir, "revoke "+before[0].Key); err != nil {
		t.Fatal(err)
	}
	if _, err := Call(dir, "tokens", nil); err != nil {
		t.Fatal(err)
	}
	if after := deviceList(t, dir); len(after) != 1 || after[0].Key == before[0].Key {
		t.Fatal("expected a newly paired device")
	}
}
