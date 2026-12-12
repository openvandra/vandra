package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
)

func memoryLimits(mib string) (high, limit uint64, err error) {
	n, err := strconv.ParseUint(mib, 10, 32)
	if err != nil || n < 128 {
		return 0, 0, errors.New("VANDRA_AGENT_MEMORY_MIB must be an integer of at least 128 MiB")
	}
	return (n * 4 / 5) << 20, n << 20, nil
}

// Only the holder executable and the limit go to systemd. The agent's
// command, environment and working directory still travel over stdin.
func scopeAgent(command []string, mib string) ([]string, error) {
	high, limit, err := memoryLimits(mib)
	if err != nil {
		return nil, err
	}
	if strings.Contains(command[0], "$") {
		return nil, errors.New("systemd-run may expand $ in the Vandra executable path")
	}
	if err := app.CheckAgentMemoryScope(0, 0); err != nil {
		return nil, fmt.Errorf("cannot move an agent out of the Node's cgroup: %w", err)
	}
	runner, err := exec.LookPath("/usr/bin/systemd-run")
	if err != nil {
		return nil, fmt.Errorf("agent memory limits require systemd-run: %w", err)
	}
	cmd := []string{runner, "--user", "--scope", "--slice-inherit",
		"--quiet", "--collect", "--no-ask-password", "--description=Vandra agent",
		"-p", fmt.Sprintf("MemoryHigh=%d", high), "-p", fmt.Sprintf("MemoryMax=%d", limit), "--"}
	return append(append(cmd, command...), mib), nil
}

func checkScope(args []string) error {
	if len(args) != 1 {
		return errors.New("expected one agent memory limit in MiB")
	}
	high, limit, err := memoryLimits(args[0])
	if err != nil {
		return err
	}
	return app.CheckAgentMemoryScope(high, limit)
}
