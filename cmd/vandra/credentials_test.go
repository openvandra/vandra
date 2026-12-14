//go:build !windows

package main

import (
	"os/exec"
	"strings"
	"testing"
)

// A Node started with the owner's token in its environment does not hand
// it to what it starts.
func TestNodeChildrenDoNotInheritTheOwnerToken(t *testing.T) {
	t.Setenv("VANDRA_TOKEN", "synthetic-owner-token")
	dropCredentials()
	out, err := exec.Command("env").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "synthetic-owner-token") {
		t.Error("a child inherited VANDRA_TOKEN")
	}
}
