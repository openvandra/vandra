package oidc

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc/oidctest"
	"github.com/openvandra/vandra/internal/admission"
	"golang.org/x/oauth2"
)

func TestOIDCPairing(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mock := &oidctest.Server{
		PublicKeys: []oidctest.PublicKey{{PublicKey: &priv.PublicKey, KeyID: "test", Algorithm: "ES256"}},
		Algorithms: []string{"ES256"},
	}
	type claims struct{ nonce, challenge string }
	var issued atomic.Pointer[claims]
	idp := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			mock.ServeHTTP(w, r)
			return
		}
		current := issued.Load()
		if current == nil || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != current.challenge ||
			r.FormValue("redirect_uri") != "https://node.example.test/auth/oidc/work/callback" {
			http.Error(w, "invalid exchange", http.StatusBadRequest)
			return
		}
		issuer := "https://" + r.Host
		issuedAt, expiry := time.Now().Unix(), time.Now().Add(time.Minute).Unix()
		subject, nonce, audience := "member-one", current.nonce, "web"
		switch r.FormValue("code") {
		case "wrong-subject":
			subject = "member-two"
		case "wrong-nonce":
			nonce = "wrong"
		case "wrong-audience":
			audience = "other-client"
		case "wrong-issuer":
			issuer = "https://other.example.test"
		case "future-iat":
			issuedAt = time.Now().Add(time.Minute).Unix()
		case "expired":
			expiry = time.Now().Add(-time.Minute).Unix()
		case "oversized":
			_, _ = w.Write([]byte(strings.Repeat("x", (1<<20)+1)))
			return
		case "slow":
			<-r.Context().Done()
			return
		}
		data, _ := json.Marshal(map[string]any{"iss": issuer, "aud": audience, "sub": subject, "nonce": nonce, "iat": issuedAt, "exp": expiry})
		w.Header().Set("Content-Type", "application/json")
		raw := oidctest.SignIDToken(priv, "test", "ES256", string(data))
		switch r.FormValue("code") {
		case "wrong-signature":
			other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			raw = oidctest.SignIDToken(other, "test", "ES256", string(data))
		case "unsigned":
			raw = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + base64.RawURLEncoding.EncodeToString(data) + "."
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "synthetic", "id_token": raw})
	}))
	defer idp.Close()
	mock.SetIssuer(idp.URL)

	const clientOrigin = "https://web.example.test"
	const nodeOrigin = "https://node.example.test"
	cfg, err := configured(settings{Origin: nodeOrigin, Clients: clientOrigin, Providers: []providerSettings{
		{ID: "work", Issuer: idp.URL, ClientID: "web", Subjects: "member-one"},
		{ID: "lab", Issuer: idp.URL, ClientID: "lab", Subjects: "member-two"},
	}}, map[string]string{"work": "synthetic", "lab": "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	client := *idp.Client()
	client.Transport = oidcTransport{client.Transport}
	client.Timeout = 100 * time.Millisecond
	cookies, err := loadCookieKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &oidcPairing{cfg: cfg, client: &client, flows: map[string]oidcFlow{}, consumed: map[string]time.Time{}, cookies: cookies}
	a.register(mux)
	send := func(method, path string, cookie *http.Cookie, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, nodeOrigin+path, strings.NewReader(body))
		r.RemoteAddr = "192.0.2.1:1234"
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Origin", origin)
		if method == "POST" && strings.HasPrefix(path, oidcPrefix+"/node/start") {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if choices := send("GET", oidcPrefix+"/providers", nil, clientOrigin, ""); choices.Code != http.StatusOK ||
		choices.Header().Get("Access-Control-Allow-Origin") != clientOrigin {
		t.Fatal("allowed frontend could not discover providers")
	}
	const untrusted = "https://other.example.test"
	if choices := send("GET", oidcPrefix+"/providers", nil, untrusted, ""); choices.Code != http.StatusForbidden ||
		choices.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("untrusted frontend received provider configuration")
	}
	verifier := oauth2.GenerateVerifier()
	startURL := func(client string) string {
		query := url.Values{"client": {client}, "challenge": {oauth2.S256ChallengeFromVerifier(verifier)}}
		return oidcPrefix + "/work/start?" + query.Encode()
	}
	if res := send("GET", startURL(untrusted), nil, "", ""); res.Code != http.StatusBadRequest {
		t.Fatal("an untrusted redirect target could start authentication")
	}
	start := func() (string, *http.Cookie) {
		t.Helper()
		res := send("GET", startURL(clientOrigin), nil, "", "")
		if res.Code != http.StatusSeeOther {
			t.Fatalf("start: %d %s", res.Code, res.Body)
		}
		redirect, err := url.Parse(res.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		q := redirect.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" || q.Get("state") == "" {
			t.Fatal("authorization lacks state, nonce or S256")
		}
		issued.Store(&claims{q.Get("nonce"), q.Get("code_challenge")})
		cookie := res.Result().Cookies()[0]
		if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Domain != "" || cookie.Path != "/" || cookie.MaxAge != int(oidcFlowTTL/time.Second) {
			t.Fatal("invalid browser binding")
		}
		return q.Get("state"), cookie
	}
	for _, code := range []string{"wrong-subject", "wrong-nonce", "wrong-audience", "wrong-issuer", "wrong-signature", "unsigned", "future-iat", "expired", "oversized", "slow"} {
		state, cookie := start()
		res := send("GET", oidcPrefix+"/work/callback?state="+state+"&code="+code, cookie, "", "")
		if res.Code != http.StatusSeeOther || res.Header().Get("Location") != clientOrigin+"/?oidc=failed" {
			t.Fatalf("%s accepted", code)
		}
	}
	// A proxy presents the same socket peer for every browser. Starts must not occupy any server-side slots.
	for range maxOIDCFlows * 3 {
		start()
	}
	if len(a.flows) != 0 || len(a.consumed) != 0 {
		t.Fatal("unauthenticated starts or rejected callbacks stored state")
	}
	state, cookie := start()
	callback := "/callback?state=" + state + "&code=verified"
	if res := send("GET", oidcPrefix+"/lab"+callback, cookie, "", ""); res.Code != http.StatusBadRequest {
		t.Fatal("callback accepted by another provider")
	}
	if res := send("GET", oidcPrefix+"/work"+callback, nil, "", ""); res.Code != http.StatusBadRequest {
		t.Fatal("callback accepted from another browser")
	}
	tampered := *cookie
	pos := len(tampered.Value) / 2
	replacement := byte('A')
	if tampered.Value[pos] == 'A' {
		replacement = 'B'
	}
	tampered.Value = tampered.Value[:pos] + string(replacement) + tampered.Value[pos+1:]
	if res := send("GET", oidcPrefix+"/work"+callback, &tampered, "", ""); res.Code != http.StatusBadRequest {
		t.Fatal("tampered cookie accepted")
	}
	request := httptest.NewRequest("GET", nodeOrigin+oidcPrefix+"/work"+callback, nil)
	request.AddCookie(cookie)
	pending, ok := a.pending(request, "work")
	if !ok {
		t.Fatal("valid cookie did not open")
	}
	pending.Expires = time.Now().Add(-time.Second).Unix()
	expired := *cookie
	expired.Value, err = a.seal(pending)
	if err != nil {
		t.Fatal(err)
	}
	if res := send("GET", oidcPrefix+"/work"+callback, &expired, "", ""); res.Code != http.StatusBadRequest {
		t.Fatal("expired cookie accepted")
	}
	res := send("GET", oidcPrefix+"/work"+callback, cookie, "", "")
	if res.Code != http.StatusSeeOther {
		t.Fatalf("callback: %d %s", res.Code, res.Body)
	}
	if replay := send("GET", oidcPrefix+"/work"+callback, cookie, "", ""); replay.Code != http.StatusBadRequest {
		t.Fatal("callback accepted twice")
	}
	landing, err := url.Parse(res.Header().Get("Location"))
	if err != nil || landing.Scheme+"://"+landing.Host != clientOrigin {
		t.Fatalf("callback did not return to the initiating frontend: %v", err)
	}
	redeem := oidcPrefix + "/redeem?receipt=" + landing.Query().Get("oidc")
	if res := send("POST", redeem, nil, nodeOrigin, verifier); res.Code != http.StatusBadRequest {
		t.Fatal("another allowed frontend could redeem the receipt")
	}
	if res := send("POST", redeem, nil, clientOrigin, oauth2.GenerateVerifier()); res.Code != http.StatusBadRequest {
		t.Fatal("a different browser verifier could redeem the receipt")
	}
	res = send("POST", redeem, nil, clientOrigin, verifier)
	var link string
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &link) != nil {
		t.Fatalf("redeem: %d %s", res.Code, res.Body)
	}
	if replay := send("POST", redeem, nil, clientOrigin, verifier); replay.Code != http.StatusBadRequest {
		t.Fatal("receipt accepted twice")
	}
	v := admission.Verification{Evidence: []byte(link), Origin: nodeOrigin}
	if a.verify(v).Allow {
		t.Fatal("evidence accepted for another origin")
	}
	v.Origin = clientOrigin
	v.NodeName = "Studio"
	if a.verify(v).Allow {
		t.Fatal("browser evidence admitted a Node")
	}
	v.NodeName = ""
	if d := a.verify(v); !d.Allow || d.Subject != "work:member-one" {
		t.Fatalf("evidence denied: %+v", d)
	}
	if a.verify(v).Allow {
		t.Fatal("evidence accepted twice")
	}
	t.Run("Node enrollment", func(t *testing.T) {
		startNode := func() (string, *http.Cookie, string) {
			t.Helper()
			verifier := oauth2.GenerateVerifier()
			body := url.Values{"provider": {"work"}, "name": {"Studio"}, "challenge": {oauth2.S256ChallengeFromVerifier(verifier)}}.Encode()
			if res := send("POST", oidcPrefix+"/node/start", nil, untrusted, body); res.Code != 400 {
				t.Fatal("foreign form accepted")
			}
			res := send("POST", oidcPrefix+"/node/start", nil, nodeOrigin, body)
			if res.Code != 303 {
				t.Fatalf("start: %d", res.Code)
			}
			login, err := url.Parse(res.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			q := login.Query()
			issued.Store(&claims{q.Get("nonce"), q.Get("code_challenge")})
			return verifier, res.Result().Cookies()[0], oidcPrefix + "/work/callback?state=" + q.Get("state")
		}
		redeem := func(secret string) *httptest.ResponseRecorder {
			return send("POST", oidcPrefix+"/node/redeem", nil, "", secret)
		}
		for _, result := range []string{"&code=wrong-subject", "&error=access_denied"} {
			verifier, cookie, callback := startNode()
			if res := send("GET", callback+result, nil, "", ""); res.Code != 400 || redeem(verifier).Code != 202 {
				t.Fatal("unbound callback changed the Node's pending state")
			}
			if res := send("GET", callback+result, cookie, "", ""); res.Code != 400 || redeem(verifier).Code != 403 {
				t.Fatal("denial did not reach the joining Node")
			}
			if res := send("GET", callback+"&code=verified", cookie, "", ""); res.Code != 400 || redeem(oauth2.GenerateVerifier()).Code != 202 {
				t.Fatal("denial was replayed or affected another verifier")
			}
		}
		verifier, cookie, callback := startNode()
		if res := send("GET", callback+"&code=verified", cookie, "", ""); res.Code != 200 {
			t.Fatalf("callback: %d", res.Code)
		}
		if res := redeem(oauth2.GenerateVerifier()); res.Code != 202 {
			t.Fatal("unrelated verifier redeemed")
		}
		if a.verify(admission.Verification{Evidence: []byte("node:" + oauth2.S256ChallengeFromVerifier(verifier)), NodeName: "Studio", Origin: nodeOrigin}).Allow {
			t.Fatal("public challenge accepted as evidence")
		}
		res := redeem(verifier)
		var evidence string
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &evidence) != nil {
			t.Fatal("missing Node evidence")
		}
		if res := redeem(verifier); res.Code != 202 {
			t.Fatal("Node authorization redeemed twice")
		}
		attempt := admission.Verification{Origin: nodeOrigin, Evidence: []byte(evidence)}
		for _, name := range []string{"", "Other"} {
			attempt.NodeName = name
			if a.verify(attempt).Allow {
				t.Fatal("evidence accepted for wrong role or Node")
			}
		}
		attempt.NodeName = "Studio"
		if !a.verify(attempt).Allow || a.verify(attempt).Allow {
			t.Fatal("expected exactly one Node admission")
		}
	})
	state, cookie = start()
	for len(a.consumed) < maxOIDCFlows {
		a.consumed[oauth2.GenerateVerifier()] = time.Now().Add(oidcFlowTTL)
	}
	if res := send("GET", oidcPrefix+"/work/callback?state="+state+"&code=verified", cookie, "", ""); res.Code != http.StatusBadRequest {
		t.Fatal("callback accepted with full replay set")
	}
	if len(a.flows) != 0 {
		t.Fatal("full replay set minted a receipt")
	}

}
