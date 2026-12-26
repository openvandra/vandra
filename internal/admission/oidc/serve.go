// Package oidc implements browser admission using an explicitly configured OIDC provider.
package oidc

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/openvandra/vandra/internal/admission"
)

func Serve(in io.Reader, out io.Writer) error {
	var a *oidcPairing
	var mux *http.ServeMux
	var dir string
	var secrets map[string]string
	var status admission.ConfigurationStatus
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
			dir = init.Dir
			var err error
			secrets, err = loadSecrets(dir)
			if err != nil {
				return nil, err
			}
			cookies, err := loadCookieKey(init.Dir)
			if err != nil {
				return nil, errors.New("cannot load OIDC cookie key")
			}
			a = &oidcPairing{client: oidcHTTP, flows: map[string]oidcFlow{}, consumed: map[string]time.Time{}, cookies: cookies}
			mux = http.NewServeMux()
			a.register(mux)
			return admission.Identity{ID: "oidc", Name: "OpenID Connect", Capabilities: []string{"knock", "http"}, Config: configSchema}, nil
		}
		if a == nil {
			return nil, errors.New("not initialized")
		}
		switch method {
		case "configure":
			cfg, next, result, err := configure(raw, dir, secrets)
			if err != nil {
				return nil, err
			}
			a.cfg = cfg
			secrets = next
			status = result
			a.flows = map[string]oidcFlow{}
			a.denied = nil
			return status, nil
		case "configuration.status":
			return status, nil
		case "verify":
			if a.cfg == nil {
				return admission.Decision{}, nil
			}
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
			if a.cfg == nil {
				return admission.HTTPResponse{Status: 404}, nil
			}
			var q admission.HTTPRequest
			if json.Unmarshal(raw, &q) != nil || !admission.ValidHTTPRequest(q) {
				return nil, errors.New("invalid HTTP request")
			}
			return a.http(q, mux)
		}
		return nil, errors.New("unknown method")
	})
}
