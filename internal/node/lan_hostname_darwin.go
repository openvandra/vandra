package node

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

func lanHostName(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// LocalHostName is in SystemConfiguration, unavailable through sysctl or a syscall.
	output, err := exec.CommandContext(ctx, "scutil", "--get", "LocalHostName").Output()
	return strings.TrimSpace(string(output)), err
}
