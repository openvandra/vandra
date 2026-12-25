package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestOnLocalNetwork(t *testing.T) {
	at := func(base string) string {
		return app.InviteLink{Network: [32]byte{1}, Key: [32]byte{2}, At: base}.String()
	}
	twin := app.InviteLink{Network: [32]byte{1}, Key: [32]byte{2}}.Twin("http://10.0.0.2:7878")
	for link, want := range map[string]bool{
		at("http://192.168.1.20:7878"): true,
		twin:                           true,
		at("http://[fe80::1]:7878"):    true,
		at("http://studio.local:7878"): true,
		at("https://node.example.com"): false,
		at("http://203.0.113.9:7878"):  false,
		"http://10.0.0.2:7878/#pair=x": false,
		"not a link\x7f":               false,
	} {
		if got := onLocalNetwork(link); got != want {
			t.Errorf("onLocalNetwork(%q) = %v, want %v", link, got, want)
		}
	}
}

func TestJoinLocalNetworkHintKeepsExitStatus(t *testing.T) {
	link := app.InviteLink{Network: [32]byte{1}, Key: [32]byte{2}, At: "http://192.168.1.20:7878"}.String()
	cause := fmt.Errorf("dial: %w", syscall.EHOSTUNREACH)
	err := joinError(link, cause)
	exit, ok := errors.AsType[*exitError](err)
	if !ok || exit.status != exitLocalNetwork || !errors.Is(err, cause) {
		t.Fatalf("lost join status or cause: %v", err)
	}
	if strings.Contains(err.Error(), "Helpers/vandra") != (runtime.GOOS == "darwin") {
		t.Fatalf("unexpected platform guidance: %v", err)
	}
	for _, other := range []error{syscall.ECONNREFUSED, &os.PathError{Op: "mkdir", Path: "state", Err: syscall.EACCES}} {
		if joinError(link, other) != other {
			t.Fatalf("misclassified %v", other)
		}
	}
}
