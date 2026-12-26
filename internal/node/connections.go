package node

import (
	"context"
	"sync"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

// maxPublishedConnections matches what the app publishes at most; past it
// the peers last in key order are left out.
const maxPublishedConnections = 320

var connectionPaths = map[string]app.ConnectionPath{
	"direct":    app.PathDirect,
	"forwarded": app.PathForwarded,
	"relayed":   app.PathRelayed,
}

// connectionsSource is what the published connections are read from: the
// Network's peers and its registrations at relays.
type connectionsSource interface {
	Watch(ctx context.Context, f func([]keywire.PeerState))
	WatchRelays(ctx context.Context) (*keywire.RelayWatch, error)
	RelayStatus() []keywire.RelayState
}

// watchConnections publishes how this Node is connected each time it
// changes, until ctx ends.
func watchConnections(ctx context.Context, net connectionsSource, publish func([]app.ConnectionInfo)) error {
	relays, err := net.WatchRelays(ctx)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	var peers []keywire.PeerState
	update := func() {
		mu.Lock()
		defer mu.Unlock()
		publish(connectionList(peers, net.RelayStatus()))
	}
	go func() {
		for range relays.Changed() {
			update()
		}
	}()
	go net.Watch(ctx, func(p []keywire.PeerState) {
		mu.Lock()
		peers = p
		mu.Unlock()
		update()
	})
	return nil
}

// connectionList is the peers of the Network that are connected, then the
// relays registered at, within the bound.
func connectionList(peers []keywire.PeerState, relays []keywire.RelayState) []app.ConnectionInfo {
	list := make([]app.ConnectionInfo, 0, min(len(peers)+len(relays), maxPublishedConnections))
	for _, r := range relays {
		if r.Connected && len(list) < maxPublishedConnections {
			list = append(list, app.ConnectionInfo{Relay: r.URL, SinceMs: r.Since.UnixMilli()})
		}
	}
	for _, p := range peers {
		path, ok := connectionPaths[p.Path.Kind]
		// A device still pairing is no member yet.
		if !ok || (p.Peer.Role != keywire.RoleMember && p.Peer.Role != keywire.RoleOwner) {
			continue
		}
		if len(list) >= maxPublishedConnections {
			break
		}
		list = append(list, app.ConnectionInfo{Peer: p.Peer.Key.String(), Path: path, Via: p.Path.Via, SinceMs: p.Since.UnixMilli()})
	}
	return list
}
