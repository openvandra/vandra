package node

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// machineName is the Mac's computer name, as set in its Sharing settings,
// or its host name.
func machineName() string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "scutil", "--get", "ComputerName").Output(); err == nil {
		if name := strings.TrimSpace(string(out)); name != "" {
			return name
		}
	}
	host, _ := os.Hostname()
	return host
}
