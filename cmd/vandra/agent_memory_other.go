//go:build !linux

package main

import "errors"

var errNoAgentScope = errors.New("VANDRA_AGENT_MEMORY_MIB requires Linux with systemd and cgroup v2")

func scopeAgent([]string, string) ([]string, error) { return nil, errNoAgentScope }
func checkScope([]string) error                     { return errNoAgentScope }
