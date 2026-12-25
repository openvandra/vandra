package app

import (
	"context"
	"fmt"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxConnections bounds the published connections: every member and
	// owner a roster holds, and the relays a Node may use.
	maxConnections = 320
	maxRelayURL    = 256
)

// ConnectionPath is how a connection to a peer runs.
type ConnectionPath int

const (
	PathDirect ConnectionPath = iota + 1
	PathForwarded
	PathRelayed
)

// ConnectionInfo is one of the Node's connections, as SetConnections
// publishes it: to a peer, by Peer, or a registration at a relay, by Relay.
type ConnectionInfo struct {
	Peer, Relay string
	Path        ConnectionPath
	// Via is the relay's URL for a relayed path, the key of the Node it runs
	// through for a forwarded one.
	Via     string
	SinceMs int64
}

func (c ConnectionInfo) row() string {
	if c.Peer != "" {
		return c.Peer
	}
	return "relay " + c.Relay
}

// SetConnections replaces the "connections" collection with list.
func (a *App) SetConnections(ctx context.Context, list []ConnectionInfo) error {
	if len(list) > maxConnections {
		return fmt.Errorf("at most %d connections may be published", maxConnections)
	}
	for _, c := range list {
		if (c.Peer == "") == (c.Relay == "") || !validKey(c.Peer) {
			return fmt.Errorf("a connection names a peer or a relay: %q, %q", c.Peer, RelayHost(c.Relay))
		}
		if len(c.Relay) > maxRelayURL || len(c.Via) > maxRelayURL {
			return fmt.Errorf("a connection's relay URL is longer than %d bytes", maxRelayURL)
		}
	}
	a.connectionsMu.Lock()
	defer a.connectionsMu.Unlock()
	listed := map[string]struct{}{}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		for _, c := range list {
			b, err := proto.Marshal(&apppb.Connection{Peer: c.Peer, Relay: c.Relay, Path: apppb.ConnectionPath(c.Path), Via: c.Via, SinceMs: c.SinceMs})
			if err != nil {
				return err
			}
			if err := tx.Put(connectionsName, c.row(), b); err != nil {
				return err
			}
			listed[c.row()] = struct{}{}
		}
		for row := range a.connectionsListed {
			if _, ok := listed[row]; !ok {
				if err := tx.Delete(connectionsName, row); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		a.connectionsListed = listed
	}
	return err
}

// validKey is whether key is empty or 64 lowercase hex characters.
func validKey(key string) bool {
	if key == "" {
		return true
	}
	if len(key) != 64 {
		return false
	}
	for _, c := range key {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
