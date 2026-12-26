package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/coder/websocket"

	"github.com/openvandra/vandra/internal/app/internal/hidden"
	"github.com/openvandra/vandra/internal/app/internal/tail"
)

const (
	// maxFrame bounds one message from app-server, which advertises 16 MiB.
	maxFrame = 16 << 20
	// maxDaemonOutput bounds what starting the daemon prints that is kept:
	// only the last line matters.
	maxDaemonOutput = 64 << 10
)

// startDaemon starts the app-server daemon of home unless it runs, and
// returns its control socket.
func (a *Agent) startDaemon(ctx context.Context) (string, error) {
	cmd := hidden.CommandContext(ctx, a.Command, "app-server", "daemon", "start")
	cmd.Env = a.env()
	out, stderr := tail.New(maxDaemonOutput), tail.New(maxDaemonOutput)
	cmd.Stdout, cmd.Stderr = out, stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("codex: starting the app-server daemon: %w: %s", err, truncate(stderr.LastLine(), maxError))
	}
	// The status is the last JSON line; progress lines come before it.
	var st struct {
		SocketPath string `json:"socketPath"`
	}
	if json.Unmarshal([]byte(out.LastLine()), &st) != nil || st.SocketPath == "" {
		return "", errors.New("codex: the app-server daemon did not report its socket")
	}
	return st.SocketPath, nil
}

// dialSocket opens a WebSocket over the daemon's unix socket.
func dialSocket(ctx context.Context, socket string) (wire, error) {
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}
	c, _, err := websocket.Dial(ctx, "ws://app-server/", &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return nil, fmt.Errorf("codex: connecting to the app-server daemon: %w", err)
	}
	c.SetReadLimit(maxFrame)
	return wsWire{c}, nil
}

type wsWire struct{ c *websocket.Conn }

func (w wsWire) read(ctx context.Context) ([]byte, error) {
	_, b, err := w.c.Read(ctx)
	return b, err
}

func (w wsWire) write(ctx context.Context, msg []byte) error {
	return w.c.Write(ctx, websocket.MessageText, msg)
}

func (w wsWire) close() error { return w.c.CloseNow() }
