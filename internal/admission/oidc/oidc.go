package oidc

import (
	"crypto/cipher"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/openvandra/vandra/internal/admission"
	"golang.org/x/oauth2"
)

const (
	oidcPrefix   = "/auth/oidc"
	oidcCookie   = "__Host-vandra-oidc"
	oidcFlowTTL  = 5 * time.Minute
	oidcGrantTTL = time.Minute
	maxOIDCFlows = 64
)

type oidcFlow struct {
	nonce, verifier   string
	client, challenge string
	subject, nodeName string
	expires           time.Time
}

type oidcPairing struct {
	cfg    *OIDCConfig
	client *http.Client

	mu       sync.Mutex
	flows    map[string]oidcFlow
	consumed map[string]time.Time
	denied   []nodeDenial
	cookies  cipher.AEAD
}

func (a *oidcPairing) register(mux *http.ServeMux) {
	mux.HandleFunc("POST "+oidcPrefix+"/node/start", a.onOrigin(a.startNode))
	mux.HandleFunc("POST "+oidcPrefix+"/node/redeem", a.onOrigin(a.redeemNode))
	mux.HandleFunc("GET "+oidcPrefix+"/providers", a.onOrigin(a.frontend("GET", a.providers)))
	mux.HandleFunc("GET "+oidcPrefix+"/{provider}/start", a.onOrigin(a.start))
	mux.HandleFunc("GET "+oidcPrefix+"/{provider}/callback", a.onOrigin(a.callback))
	mux.HandleFunc("POST "+oidcPrefix+"/redeem", a.onOrigin(a.frontend("POST", a.redeem)))
	mux.HandleFunc("OPTIONS "+oidcPrefix+"/providers", a.onOrigin(a.frontend("GET", nil)))
	mux.HandleFunc("OPTIONS "+oidcPrefix+"/redeem", a.onOrigin(a.frontend("POST", nil)))
}

func (a *oidcPairing) onOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		at, err := httpsOrigin("https://" + r.Host)
		if err != nil || at.Host != a.cfg.origin.Host || r.TLS == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next(w, r)
	}
}

func (a *oidcPairing) frontend(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		from := r.Header.Get("Origin")
		w.Header().Add("Vary", "Origin")
		if from == "" && r.Method == http.MethodGet {
			next(w, r)
			return
		}
		if !a.cfg.clients[from] {
			http.Error(w, "origin is not allowed to pair", http.StatusForbidden)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", from)
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", method)
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

func (a *oidcPairing) providers(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Vandra-Node-Enrollment", "1")
	type choice struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	choices := make([]choice, 0, len(a.cfg.providers))
	for _, id := range slices.Sorted(maps.Keys(a.cfg.providers)) {
		choices = append(choices, choice{id, a.cfg.providers[id].name})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(choices)
}

func (a *oidcPairing) start(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	p := a.cfg.providers[provider]
	if p == nil {
		http.NotFound(w, r)
		return
	}
	a.begin(w, r, provider, r.URL.Query().Get("client"), r.URL.Query().Get("challenge"), "")
}

func (a *oidcPairing) begin(w http.ResponseWriter, r *http.Request, provider, client, challenge, nodeName string) {
	p := a.cfg.providers[provider]
	if !a.cfg.clients[client] || !validOIDCNonce(challenge) {
		oidcFailed(w)
		return
	}
	callback := a.cfg.origin.String() + oidcPrefix + "/" + provider + "/callback"
	conn, err := p.connect(r.Context(), a.client, callback)
	if err != nil {
		oidcReturn(w, r, client, "failed")
		return
	}
	state := oauth2.GenerateVerifier()
	f := pendingLogin{NodeName: nodeName, State: state, Provider: provider, Nonce: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(), Client: client, Challenge: challenge, Expires: time.Now().Add(oidcFlowTTL).Unix()}
	cookie, err := a.seal(f)
	if err != nil {
		oidcReturn(w, r, client, "failed")
		return
	}
	// __Host prevents Domain-cookie injection; AEAD binds the cookie to the provider callback path.
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: cookie, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: int(oidcFlowTTL / time.Second)})
	http.Redirect(w, r, conn.oauth.AuthCodeURL(state, oidc.Nonce(f.Nonce), oauth2.S256ChallengeOption(f.Verifier)), http.StatusSeeOther)
}

func (a *oidcPairing) callback(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	p := a.cfg.providers[provider]
	if p == nil {
		http.NotFound(w, r)
		return
	}
	query := r.URL.Query()
	pending, ok := a.pending(r, provider)
	if !ok || a.wasConsumed(pending.State) || (pending.NodeName != "" && a.nodeDenied(pending.Challenge)) {
		oidcFailed(w)
		return
	}
	f := oidcFlow{nonce: pending.Nonce, verifier: pending.Verifier, client: pending.Client, challenge: pending.Challenge}
	code := query.Get("code")
	if code == "" || query.Get("error") != "" || (query.Has("iss") && query.Get("iss") != p.issuer) ||
		!a.authorize(r, p, code, provider, &f) {
		if pending.NodeName != "" {
			a.denyNode(pending)
			oidcFailed(w)
			return
		}
		oidcReturn(w, r, f.client, "failed")
		return
	}
	if !a.consume(pending.State, time.Unix(pending.Expires, 0)) {
		if pending.NodeName != "" {
			a.denyNode(pending)
		}
		oidcFailed(w)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	if pending.NodeName != "" {
		if !a.save("node:"+f.challenge, oidcFlow{subject: provider + ":" + f.subject, nodeName: pending.NodeName, client: f.client, expires: time.Now().Add(oidcGrantTTL)}) {
			a.denyNode(pending)
			oidcFailed(w)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "Sign-in complete. Return to the joining Node.")
		return
	}
	receipt := oauth2.GenerateVerifier()
	if !a.save(receipt, oidcFlow{client: f.client, challenge: f.challenge, subject: provider + ":" + f.subject, expires: time.Now().Add(oidcGrantTTL)}) {
		oidcReturn(w, r, f.client, "failed")
		return
	}
	oidcReturn(w, r, f.client, receipt)
}

func (a *oidcPairing) redeem(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 43))
	verifier := string(raw)
	if err != nil || !validOIDCNonce(verifier) {
		oidcFailed(w)
		return
	}
	from, challenge := r.Header.Get("Origin"), oauth2.S256ChallengeFromVerifier(verifier)
	f, ok := a.take(r.URL.Query().Get("receipt"), func(f oidcFlow) bool {
		return f.client == from && oidcEqual(f.challenge, challenge)
	})
	if !ok {
		oidcFailed(w)
		return
	}
	evidence := oauth2.GenerateVerifier()
	if !a.save(evidence, oidcFlow{client: from, subject: f.subject, expires: time.Now().Add(oidcGrantTTL)}) {
		oidcFailed(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(evidence)
}

func (a *oidcPairing) verify(v admission.Verification) admission.Decision {
	if !validOIDCNonce(string(v.Evidence)) {
		return admission.Decision{}
	}
	f, ok := a.take(string(v.Evidence), func(f oidcFlow) bool {
		return f.challenge == "" && f.client == v.Origin && f.nodeName == v.NodeName
	})
	return admission.Decision{Allow: ok, Subject: f.subject}
}

func validOIDCNonce(value string) bool {
	if len(value) != 43 {
		return false
	}
	var b [32]byte
	n, err := base64.RawURLEncoding.Strict().Decode(b[:], []byte(value))
	return err == nil && n == len(b)
}

func oidcEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func oidcReturn(w http.ResponseWriter, r *http.Request, client, receipt string) {
	http.Redirect(w, r, client+"/?oidc="+receipt, http.StatusSeeOther)
}

func oidcFailed(w http.ResponseWriter) {
	http.Error(w, "OIDC pairing failed. Return to Vandra and try again.", http.StatusBadRequest)
}

func (a *oidcPairing) authorize(r *http.Request, p *oidcProvider, code, provider string, f *oidcFlow) bool {
	if _, err := p.connect(r.Context(), a.client, a.cfg.origin.String()+oidcPrefix+"/"+provider+"/callback"); err != nil {
		return false
	}
	return p.authorize(r.Context(), a.client, code, f)
}
