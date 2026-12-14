package main

import "os"

// cliCredentials are what the CLI reads to call a Node as its owner. The
// Node needs none of them, and everything it starts inherits its
// environment: agents, plugins, terminals, watches.
var cliCredentials = []string{"VANDRA_TOKEN"}

func dropCredentials() {
	for _, k := range cliCredentials {
		_ = os.Unsetenv(k)
	}
}
