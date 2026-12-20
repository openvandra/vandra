package relaunch

import (
	"slices"
	"testing"
)

func TestEnvironmentKeepsNodeSettingsOnly(t *testing.T) {
	vars := map[string]string{"SystemRoot": "system", "VANDRA_DIR": "node", "VANDRA_TOKEN": "private", "EXTRA": "private"}
	env := Environment(func(k string) string { return vars[k] })
	if len(env) != 2 || !slices.Contains(env, "SystemRoot=system") || !slices.Contains(env, "VANDRA_DIR=node") {
		t.Fatal("unexpected relaunch environment")
	}
}
