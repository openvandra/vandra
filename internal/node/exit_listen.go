package node

import (
	"errors"

	"net"
	"os"
	"path/filepath"
	"syscall"
)

func listenExit(dir, requested string) (net.Listener, error) {
	address := requested
	path := filepath.Join(dir, "listen")
	ephemeral := requested == "127.0.0.1:0"
	if ephemeral {
		if b, err := os.ReadFile(path); err == nil {
			address = string(b)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, listenerError(err)
		}
	}
	ln, err := net.Listen("tcp", address)
	if err != nil && ephemeral && address != requested && errors.Is(err, syscall.EADDRINUSE) {
		ln, err = net.Listen("tcp", requested)
		if err == nil {
			// Keep this across restarts: older direct-only grants still have the old port.
			if saveErr := writeFile(filepath.Join(dir, "port-changed"), []byte("true")); saveErr != nil {
				_ = ln.Close()
				return nil, listenerError(saveErr)
			}
		}
	}
	if err != nil {
		return nil, listenerError(err)
	}
	if ephemeral {
		if err := writeFile(path, []byte(ln.Addr().String())); err != nil {
			_ = ln.Close()
			return nil, listenerError(err)
		}
	}
	return ln, nil
}

var ExitTLSFailure = errors.New("exit listener: code=tls")

func listenerError(err error) error {
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return errors.New("exit listener: code=in_use")
	case errors.Is(err, os.ErrPermission):
		return errors.New("exit listener: code=permission")
	default:
		return errors.New("exit listener: code=unknown")
	}
}

func IsListenerFailure(msg string) bool {
	switch msg {
	case "exit listener: code=in_use", "exit listener: code=permission", "exit listener: code=unknown", ExitTLSFailure.Error():
		return true
	}
	return false
}
