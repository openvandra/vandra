package node

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"unicode"

	"github.com/openvandra/keywire/go"
)

// pairingVia is the way a pairing's request came to the Node, as its
// handler saw it: a context key holding a pairingWay.
type pairingVia struct{}

// pairingWay is "loopback", "local network" or "direct", and the page the
// request came from, if a browser's.
type pairingWay struct{ via, origin string }

// withPairingVia notes on r's context how the request came.
func withPairingVia(r *http.Request) *http.Request {
	via := "direct"
	if from, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		switch a := from.Addr().Unmap(); {
		case a.IsLoopback():
			via = "loopback"
		case a.IsPrivate() || a.IsLinkLocalUnicast():
			via = "local network"
		}
	}
	way := pairingWay{via: via, origin: r.Header.Get("Origin")}
	return r.WithContext(context.WithValue(r.Context(), pairingVia{}, way))
}

// logPairingAsked says that a device or Node asks to be let in, so every
// request can be traced to where it came from: what asks, by which
// method, its name, and the way and page it came by. Nothing secret is
// logged: no key, code, password or evidence.
func logPairingAsked(ctx context.Context, log *slog.Logger, p keywire.Pairing) {
	kind := "device"
	if p.Request.Kind == keywire.PairNode {
		kind = "node"
	}
	method := "knock"
	if p.Method == keywire.PairInvite {
		method = "invite"
	}
	data := decodePairData(p.Request.Data)
	switch {
	case data.Password != "":
		method += " with password"
	case data.Admission != "":
		method += " with " + printable(data.Admission)
	}
	way, _ := ctx.Value(pairingVia{}).(pairingWay)
	if p.Relayed {
		way.via = "relay"
	}
	log.Info("asked to be let in", "kind", kind, "method", method, "name", printable(p.Request.Name),
		"via", way.via, "origin", printable(way.origin))
}

// printable bounds what a requester sent to a short line of printable text.
func printable(s string) string {
	out := make([]rune, 0, 64)
	for _, r := range s {
		if len(out) == cap(out) {
			break
		}
		if !unicode.IsPrint(r) {
			r = '?'
		}
		out = append(out, r)
	}
	return string(out)
}
