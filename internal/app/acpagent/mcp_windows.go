//go:build windows

package acpagent

import (
	"net"
	"net/http"
)

func listenMCP(string) (net.Listener, string, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}
	return ln, "http://" + ln.Addr().String(), nil
}

func detachMCPListener(net.Listener) {}

func mcpTransport(address string) (baseURL string, transport *http.Transport, retryable bool, err error) {
	return tcpMCPTransport(address)
}
