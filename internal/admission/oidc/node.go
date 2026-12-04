package oidc

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/oauth2"
)

func validNodeName(name string) bool {
	return len(name) > 0 && len(name) <= 64 && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (a *oidcPairing) startNode(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != a.cfg.origin.String() || r.ParseForm() != nil {
		oidcFailed(w)
		return
	}
	provider, name := r.PostForm.Get("provider"), r.PostForm.Get("name")
	if a.cfg.providers[provider] == nil || !validNodeName(name) {
		oidcFailed(w)
		return
	}
	a.begin(w, r, provider, a.cfg.origin.String(), r.PostForm.Get("challenge"), name)
}

// Denials have their own bound so failed callbacks cannot exhaust admission grants.
type nodeDenial struct {
	challenge string
	expires   time.Time
}

func (a *oidcPairing) denyNode(p pendingLogin) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.denied) == maxOIDCFlows {
		copy(a.denied, a.denied[1:])
		a.denied = a.denied[:maxOIDCFlows-1]
	}
	a.denied = append(a.denied, nodeDenial{p.Challenge, time.Unix(p.Expires, 0)})
}

func (a *oidcPairing) nodeDenied(challenge string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, d := range a.denied {
		if d.challenge == challenge && time.Now().Before(d.expires) {
			return true
		}
	}
	return false
}

func (a *oidcPairing) redeemNode(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 43))
	if err != nil || !validOIDCNonce(string(raw)) || r.Header.Get("Origin") != "" {
		oidcFailed(w)
		return
	}
	challenge := oauth2.S256ChallengeFromVerifier(string(raw))
	f, ok := a.take("node:"+challenge, func(f oidcFlow) bool { return f.nodeName != "" })
	if !ok {
		if a.nodeDenied(challenge) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	evidence := oauth2.GenerateVerifier()
	f.expires = time.Now().Add(oidcGrantTTL)
	if !a.save(evidence, f) {
		oidcFailed(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(evidence)
}
