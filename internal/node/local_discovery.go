package node

import (
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/discovery"
)

// A browser on this computer finds its Node without a relay: the page asks
// the Node at its loopback address, and knocks there to pair. Only the
// pages that may are let read the answer, or knock: the official web
// app's, the Node's Relay pages', and the Node's own.

// loopbackRequest says whether r came to the Node at a loopback address,
// from this computer, as a browser here sends it: not, as a tunnel or
// proxy here forwards it, for another host's name.
func loopbackRequest(r *http.Request) bool {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !from.Addr().IsLoopback() {
		return false
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if host == "localhost" {
		return true
	}
	to, err := netip.ParseAddr(host)
	return err == nil && to.IsLoopback()
}

// knockingOrigin says whether r comes from a page that may find and knock
// on this Node from this computer.
func knockingOrigin(r *http.Request, pages func() []discovery.RelayPage) bool {
	from := r.Header.Get("Origin")
	if from == "" || !loopbackRequest(r) {
		return false
	}
	return mayKnockFrom(from, pages) || ownPage(from, r.Host)
}

// ownPage says whether origin is the Node's own page at a loopback address
// and the port host names.
func ownPage(origin, host string) bool {
	rest, ok := strings.CutPrefix(origin, "http://")
	if !ok {
		return false
	}
	h, port, err := net.SplitHostPort(rest)
	_, want, err2 := net.SplitHostPort(host)
	if err != nil || err2 != nil || port != want {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(strings.Trim(h, "[]"))
	return err == nil && ip.IsLoopback()
}

// localKnocks is the Node's own WebSocket, which also takes knocks from a
// page that may knock.
func localKnocks(network *keywire.Network, pages func() []discovery.RelayPage) http.Handler {
	knocks := network.Knocks()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if knockingOrigin(r, pages) {
			knocks.ServeHTTP(w, r)
			return
		}
		network.ServeHTTP(w, r)
	})
}

// localAnswer is what the page learns: what a relay's nearby lookup says
// of the Node, and the other Nodes it heard advertised on the local
// network; nothing secret.
type localAnswer struct {
	Node   localNode `json:"node"`
	Nearby []lanNode `json:"nearby"`
}

// localNode is the Node's own entry.
type localNode struct {
	Network     string `json:"network"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	NetworkName string `json:"networkName,omitempty"`
	Password    bool   `json:"password"`
}

// localDiscovery answers GET /discovery at the Node's loopback address.
func localDiscovery(id identity, password *entry, seen *lanSeen, pages func() []discovery.RelayPage) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopbackRequest(r) {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Origin") != "" {
			if !knockingOrigin(r, pages) {
				http.Error(w, "not allowed", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
			w.Header().Set("Vary", "Origin")
		}
		switch r.Method {
		case http.MethodOptions:
			w.Header().Set("Access-Control-Allow-Methods", "GET")
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			name, _ := id.Roster.NetworkName()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(localAnswer{Node: localNode{
				Network: hex.EncodeToString(id.Network[:]), Key: hex.EncodeToString(id.Keypair.Public[:]),
				Name: id.name(), NetworkName: name, Password: password.enabled(),
			}, Nearby: seen.list()})
		default:
			w.Header().Set("Allow", "GET, OPTIONS")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
