package netroute

import (
	"context"
	"os/exec"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// scutilTimeout and scutilOutput bound asking macOS for its proxy
// settings, a few lines.
const (
	scutilTimeout = 5 * time.Second
	scutilOutput  = 64 << 10
)

// System is the proxy macOS's network settings set, which a Node that
// launchd started has no variable for.
func System(ctx context.Context) (Route, bool) {
	out, err := agentprocess.Bounded(ctx, exec.Command("/usr/sbin/scutil", "--proxy"), false, scutilTimeout, scutilOutput)
	if err != nil {
		return Route{}, false
	}
	return fromScutil(string(out))
}
