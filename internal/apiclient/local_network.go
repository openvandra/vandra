package apiclient

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"syscall"
)

// LocalNetworkHost recognizes a LAN address without resolving a name.
func LocalNetworkHost(host string) bool {
	if strings.HasSuffix(host, ".local") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

// LocalNetworkError keeps the cause: macOS can report a denied LAN
// connection as an unreachable host, which can also mean the Node is offline.
func LocalNetworkError(err error, local bool) error {
	if runtime.GOOS != "darwin" || err == nil {
		return err
	}
	op, network := errors.AsType[*net.OpError](err)
	if network {
		switch addr := op.Addr.(type) {
		case *net.TCPAddr:
			local = addr.IP.IsPrivate() || addr.IP.IsLinkLocalUnicast()
		case *net.UnixAddr:
			return err
		}
	}
	denied := network && (errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES))
	if !local || (!denied && !errors.Is(err, syscall.EHOSTUNREACH)) {
		return err
	}
	return fmt.Errorf("%w. If macOS blocked local network access, open System Settings → Privacy & Security → Local Network, turn on Vandra, then retry. For CLI or MCP, use /Applications/Vandra.app/Contents/Helpers/vandra", err)
}
