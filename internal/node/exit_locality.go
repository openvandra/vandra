package node

import (
	"context"
	"log/slog"
	"net"
	"strconv"
	"time"

	"github.com/Bowl42/keywire/go/locality"
	"github.com/Bowl42/vandra/internal/app"
)

// Locality proves the Exit's own LAN listener, never the parent Node's address.
func startExitLocality(ctx context.Context, id identity, listener net.Listener, lan bool, log *slog.Logger) {
	host, portString, _ := net.SplitHostPort(listener.Addr().String())
	if !lan && !net.ParseIP(host).IsUnspecified() {
		return
	}
	port, _ := strconv.ParseUint(portString, 10, 16)
	go func() {
		reported := false
		for {
			closeProof, err := locality.Serve(ctx, locality.Options{Domain: app.Domain, Network: id.Network, HostKey: id.Keypair.Public, Signer: id.Signer, Roster: id.Roster, TCPPort: uint16(port)})
			if err == nil {
				<-ctx.Done()
				closeProof()
				return
			}
			if ctx.Err() != nil {
				return
			}
			if !reported {
				log.Warn("Exit LAN discovery is unavailable; existing paths remain enabled", "err", err)
				reported = true
			}
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
}
