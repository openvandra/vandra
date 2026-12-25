package main

import (
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/node"
)

func TestChooseFound(t *testing.T) {
	found := []node.Found{{Name: "Desk", Key: "aa", Link: "desk"}, {Name: "Laptop", Key: "bb", Link: "laptop"}}
	var out strings.Builder
	if link, err := chooseFound(found, strings.NewReader("2\n"), &out); err != nil || link != "laptop" {
		t.Fatalf("chose %q, %v", link, err)
	}
	if !strings.Contains(out.String(), "1. Desk") || !strings.Contains(out.String(), "2. Laptop") {
		t.Fatalf("listed %q", out.String())
	}
	for _, answer := range []string{"0\n", "3\n", "x\n", ""} {
		if _, err := chooseFound(found, strings.NewReader(answer), &out); err == nil {
			t.Errorf("answer %q chose", answer)
		}
	}
	if _, err := chooseFound(nil, strings.NewReader("1\n"), &out); err == nil || !strings.Contains(err.Error(), "invite link") {
		t.Fatalf("nothing found: %v", err)
	}
}

func TestDiscoverArguments(t *testing.T) {
	for _, args := range [][]string{{"extra"}, {"--wait", "0s"}, {"--wait", "2m"}} {
		if err := runDiscover(args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("discover %v: %v", args, err)
		}
	}
}
