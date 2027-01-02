//go:build !windows

package acpagent

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func listenMCP(socket string) (net.Listener, string, error) {
	if socket == "" {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, "", err
		}
		return ln, "http://" + ln.Addr().String(), nil
	}
	_ = os.Remove(socket)
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return nil, "", err
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = ln.Close()
		return nil, "", err
	}
	return ln, "unix://" + socket, nil
}

func detachMCPListener(ln net.Listener) {
	if u, ok := ln.(*net.UnixListener); ok {
		u.SetUnlinkOnClose(false)
	}
}

func mcpTransport(address string) (baseURL string, transport *http.Transport, retryable bool, err error) {
	if len(address) > len("unix://") && address[:len("unix://")] == "unix://" {
		sock := address[len("unix://"):]
		if !filepath.IsAbs(sock) {
			return "", nil, false, errors.New("invalid ACP MCP endpoint")
		}
		tr := &http.Transport{
			Proxy:           nil,
			MaxConnsPerHost: maxMCPCalls + 2,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sock)
			},
		}
		return "http://vandra.local", tr, true, nil
	}
	return tcpMCPTransport(address)
}
