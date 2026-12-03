// Package oidc implements browser admission using an explicitly configured OIDC provider.
package oidc

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/Bowl42/vandra/internal/admission"
)

func Serve(in io.Reader, out io.Writer) error {
	var a *oidcPairing
	var mux *http.ServeMux
	return admission.Serve(in, out, func(method string, raw json.RawMessage) (any, error) {
		if method == "initialize" {
			if a != nil {
				return nil, errors.New("already initialized")
			}
			var init struct {
				Dir string `json:"dir"`
			}
			if json.Unmarshal(raw, &init) != nil || init.Dir == "" {
				return nil, errors.New("missing directory")
			}
			cfg := oidcFromEnv(os.Environ(), slog.New(slog.DiscardHandler))
			if cfg == nil {
				return nil, errors.New("invalid OIDC configuration")
			}
			cookies, err := loadCookieKey(init.Dir)
			if err != nil {
				return nil, errors.New("cannot load OIDC cookie key")
			}
			a = &oidcPairing{cfg: cfg, client: oidcHTTP, flows: map[string]oidcFlow{}, consumed: map[string]time.Time{}, cookies: cookies}
			mux = http.NewServeMux()
			a.register(mux)
			return admission.Identity{ID: "oidc", Name: "OpenID Connect", Capabilities: []string{"knock", "http"}}, nil
		}
		if a == nil {
			return nil, errors.New("not initialized")
		}
		switch method {
		case "verify":
			var v admission.Verification
			if json.Unmarshal(raw, &v) != nil {
				return nil, errors.New("invalid evidence")
			}
			key, err := hex.DecodeString(v.DevicePublicKey)
			if err != nil || len(key) != 32 || len(v.Evidence) > admission.MaxEvidence || len(v.Origin) > 2048 {
				return nil, errors.New("invalid verification")
			}
			return a.verify(v), nil
		case "http":
			var q admission.HTTPRequest
			if json.Unmarshal(raw, &q) != nil || !admission.ValidHTTPRequest(q) {
				return nil, errors.New("invalid HTTP request")
			}
			return a.http(q, mux)
		}
		return nil, errors.New("unknown method")
	})
}
