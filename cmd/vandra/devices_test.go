package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/node"
)

func TestPrintDevices(t *testing.T) {
	var out bytes.Buffer
	if err := printDevices(&out, []node.Device{
		{Key: strings.Repeat("ab", 32), Name: "Phone", PairedMs: 1700000000000},
		{Key: strings.Repeat("cd", 32), Name: "App", PairedMs: 1700000000000, LastSeenMs: 1700003600000, App: true},
		{Key: strings.Repeat("ef", 32), Name: "Handed", PairedMs: 1700000000000, Temporary: true},
	}, time.UTC); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("output: %q", out.String())
	}
	if got := strings.Join(strings.Fields(lines[0]), " "); got != "KEY KIND NAME PAIRED LAST SEEN" {
		t.Fatalf("header: %q", got)
	}
	if got := strings.Fields(lines[1]); strings.Join(got, " ") != "abababababab device Phone 2023-11-14 22:13 never" {
		t.Fatalf("unseen device: %v", got)
	}
	if got := strings.Fields(lines[2]); strings.Join(got, " ") != "cdcdcdcdcdcd app App 2023-11-14 22:13 2023-11-14 23:13" {
		t.Fatalf("seen device: %v", got)
	}
	if got := strings.Fields(lines[3]); got[1] != "temporary" {
		t.Fatalf("temporary device: %v", got)
	}
}

func TestDevicesArguments(t *testing.T) {
	for _, args := range [][]string{{"extra"}, {"revoke"}, {"revoke", "abcd", "ef01"}} {
		if err := runDevices(args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Errorf("devices %v: %v", args, err)
		}
	}
}
