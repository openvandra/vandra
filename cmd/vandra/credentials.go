package main

import "os"

// cliCredentials are what the CLI reads to call a Node as its owner.
var cliCredentials = []string{"VANDRA_TOKEN"}

// usesCredentials are the commands that call a Node with them. Every
// other command, the Node and what it runs for agents and borrowers
// among them, drops them so that nothing it starts inherits them.
var usesCredentials = map[string]bool{"api": true, "mcp": true, "compact": true, "compact-policy": true, "session-parent": true}

func dropCredentials(command string) {
	if usesCredentials[command] {
		return
	}
	for _, k := range cliCredentials {
		_ = os.Unsetenv(k)
	}
}
