package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Prints the token it inherited, when started by the test below.
func TestCredentialsHelper(t *testing.T) {
	if os.Getenv("VANDRA_TEST_PRINT_TOKEN") == "1" {
		fmt.Print("token=" + os.Getenv("VANDRA_TOKEN"))
	}
}

// What the Node, a lending Exit and the plugins start does not inherit the
// owner's token; the commands that call a Node with it keep it.
func TestChildrenInheritTheOwnerTokenOnlyFromAPICommands(t *testing.T) {
	for command, keeps := range map[string]bool{
		"node": false, "exit": false, "agent-plugin": false,
		"api": true, "mcp": true, "compact": true, "compact-policy": true, "session-parent": true,
	} {
		t.Setenv("VANDRA_TOKEN", "synthetic-owner-token")
		t.Setenv("VANDRA_TEST_PRINT_TOKEN", "1")
		dropCredentials(command)
		out, err := exec.Command(os.Args[0], "-test.run=^TestCredentialsHelper$").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(out), "token=synthetic-owner-token"); got != keeps {
			t.Errorf("%s: a child inherited the token: %v", command, got)
		}
	}
}
