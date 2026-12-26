package browser

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/openvandra/vandra/internal/app/internal/hidden"
)

// portWait bounds how long the browser takes to say its port.
const portWait = 20 * time.Second

// launchPort starts the browser driven through a port of this machine
// only, which it picks and writes in its profile, for a system that
// passes a child no pipe by number.
func launchPort(ctx context.Context, path, profile, agent string) (*Browser, error) {
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return nil, err
	}
	written := filepath.Join(profile, "DevToolsActivePort")
	_ = os.Remove(written)
	cmd := hidden.Command(path, args(profile, "--remote-debugging-port=0", agent)...)
	cmd.Args = append(cmd.Args, "--remote-debugging-address=127.0.0.1")
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b := &Browser{cmd: cmd, handlers: map[string]func(Event){}, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(b.exited)
	}()
	address, err := activePort(ctx, written, b.exited)
	if err != nil {
		b.kill()
		return nil, err
	}
	ws, _, err := websocket.Dial(ctx, address, nil)
	if err != nil {
		b.kill()
		return nil, err
	}
	ws.SetReadLimit(maxMessage)
	life, stop := context.WithCancel(context.Background())
	go func() {
		<-b.exited
		stop()
		_ = ws.CloseNow()
	}()
	next := func() ([]byte, error) {
		_, data, err := ws.Read(life)
		return data, err
	}
	send := func(ctx context.Context, msg []byte) error { return ws.Write(ctx, websocket.MessageText, msg) }
	b.c = newConn(next, send, b.dispatch)
	return b, nil
}

// activePort reads the address the browser writes to file once its port
// is open.
func activePort(ctx context.Context, file string, exited <-chan struct{}) (string, error) {
	deadline := time.After(portWait)
	for {
		if f, err := os.Open(file); err == nil {
			sc := bufio.NewScanner(f)
			var lines []string
			for sc.Scan() {
				lines = append(lines, strings.TrimSpace(sc.Text()))
			}
			_ = f.Close()
			if len(lines) >= 2 {
				if port, err := strconv.Atoi(lines[0]); err == nil && port > 0 && strings.HasPrefix(lines[1], "/devtools/browser/") {
					return fmt.Sprintf("ws://127.0.0.1:%d%s", port, lines[1]), nil
				}
			}
		}
		select {
		case <-exited:
			return "", fmt.Errorf("browser: exited before opening its port")
		case <-deadline:
			return "", fmt.Errorf("browser: no port after %s", portWait)
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
