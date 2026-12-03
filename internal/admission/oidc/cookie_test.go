package oidc

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestCookieKeyPersistenceAndProviderBinding(t *testing.T) {
	dir := t.TempDir()
	key, err := loadCookieKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://node.example.test")
	a := &oidcPairing{cfg: &OIDCConfig{origin: origin, clients: map[string]bool{origin.String(): true}}, cookies: key}
	f := pendingLogin{State: oauth2.GenerateVerifier(), Nonce: oauth2.GenerateVerifier(), Verifier: oauth2.GenerateVerifier(), Challenge: oauth2.GenerateVerifier(), Provider: "work", Client: origin.String(), Expires: time.Now().Add(oidcFlowTTL).Unix()}
	sealed, err := a.seal(f)
	if err != nil {
		t.Fatal(err)
	}
	a.cookies, err = loadCookieKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", origin.String()+oidcPrefix+"/work/callback?state="+f.State, nil)
	r.AddCookie(&http.Cookie{Name: oidcCookie, Value: sealed})
	if got, ok := a.pending(r, "work"); !ok || got != f {
		t.Fatal("cookie did not survive key reload")
	}
	if _, ok := a.pending(r, "other"); ok {
		t.Fatal("cookie accepted for another provider path")
	}
	r.URL.RawQuery = "state=" + oauth2.GenerateVerifier()
	if _, ok := a.pending(r, "work"); ok {
		t.Fatal("cookie accepted for another state")
	}
	info, err := os.Stat(filepath.Join(dir, "cookie.key"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("cookie key permissions are not private")
	}
	if err := os.WriteFile(filepath.Join(dir, "cookie.key"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCookieKey(dir); err == nil {
		t.Fatal("invalid existing key was replaced")
	}
}
