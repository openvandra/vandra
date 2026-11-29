package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestEndpointCommands(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	run := func(args ...string) error { return endpointCommand(append(args, "--dir", dir), &out) }
	if err := run("add", "https://node.test/"); err != nil {
		t.Fatal(err)
	}
	if err := run("list"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "wss://node.test/ws\n" {
		t.Fatalf("list = %q", out.String())
	}
	if err := endpointCommand([]string{"remove", "--dir", dir, "https://node.test"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run("list"); err != nil || out.Len() != 0 {
		t.Fatalf("empty list: %q %v", out.String(), err)
	}
}

func TestEndpointValidation(t *testing.T) {
	for _, args := range [][]string{nil, {"unknown"}, {"add"}, {"remove"}, {"list", "extra"}, {"add", "ftp://node.test"}, {"add", "https://node.test/path"}, {"add", "ws://node.test/a b"}, {"add", "ws://"}} {
		var out bytes.Buffer
		if err := endpointCommand(append(args, "--dir", t.TempDir()), &out); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	dir := t.TempDir()
	var out bytes.Buffer
	for i := range 6 {
		if err := endpointCommand([]string{"add", fmt.Sprintf("ws://node%d.test/ws", i), "--dir", dir}, &out); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ url, want string }{{"ws://node0.test/ws", "duplicate"}, {"ws://extra.test/ws", "at most 6"}} {
		if err := endpointCommand([]string{"add", tc.url, "--dir", dir}, &out); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("validation = %v, want %s", err, tc.want)
		}
	}
}
