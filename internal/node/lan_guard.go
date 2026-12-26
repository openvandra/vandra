package node

import (
	"net/http"
	"net/netip"

	"github.com/openvandra/keywire/go/nodekit/lan"
)

func lanGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || (!lan.Local(remote.Addr()) && !remote.Addr().Unmap().IsLoopback()) {
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
