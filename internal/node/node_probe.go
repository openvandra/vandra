package node

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
)

// probeAnswer is what GET /vandra says: that a Vandra Node serves here,
// which its page at "/" says to anyone anyway; and, to its own page where
// that page may knock on it, which Node it is.
type probeAnswer struct {
	Enrollment *enrollmentAdvertisement `json:"enrollment,omitempty"`
	Vandra     string                   `json:"vandra"`
	Node       *localNode               `json:"node,omitempty"`
}

// nodeProbe answers GET /vandra to any page, so that a page given an
// address can tell a Node from a relay or nothing. Only a page that may
// knock learns which Node it is, no more than the Node announces on the
// local network: at a loopback address, its own page; at its LAN
// listener, those lanMayKnock says, and at configured trusted hosts.
func nodeProbe(id identity, password *entry, lanMayKnock func(*http.Request) bool, trusted trustedPairingHosts, settings *admissionSettings) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from := r.Header.Get("Origin")
		own := from == "" || from == "http://"+r.Host
		told := own && !pairingOverHTTPS(r) && loopbackRequest(r)
		if lanMayKnock != nil {
			told = lanMayKnock(r)
		}
		told = told || trusted.allows(r, true)
		switch {
		case !own && told:
			w.Header().Set("Access-Control-Allow-Origin", from)
			w.Header().Set("Vary", "Origin")
		case !own:
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		switch r.Method {
		case http.MethodOptions:
			w.Header().Set("Access-Control-Allow-Methods", "GET")
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
			w.WriteHeader(http.StatusNoContent)
		case http.MethodGet:
			answer := probeAnswer{Vandra: "node"}
			if told {
				name, _ := id.Roster.NetworkName()
				answer.Node = &localNode{
					Network: hex.EncodeToString(id.Network[:]), Key: hex.EncodeToString(id.Keypair.Public[:]),
					Name: id.publishedName(), NetworkName: name, Password: password.enabled(),
				}
				if challenge := r.URL.Query().Get("enrollment"); challenge != "" && settings != nil && from == "" {
					answer.Enrollment = id.advertiseEnrollment(challenge, settings.oidcOrigin())
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_ = json.NewEncoder(w).Encode(answer)
		default:
			w.Header().Set("Allow", "GET, OPTIONS")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
