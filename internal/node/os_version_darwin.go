package node

import (
	"context"
	"os/exec"
	"time"
)

// osVersion is macOS's product version, such as "26.1".
func osVersion() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	return boundOSVersion(string(out))
}
