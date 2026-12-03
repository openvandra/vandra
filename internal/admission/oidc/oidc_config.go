package oidc

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

const maxOIDCProviders = 8

var oidcProviderID = regexp.MustCompile("^[a-z][a-z0-9]{0,23}$")

type OIDCConfig struct {
	origin    *url.URL
	clients   map[string]bool
	providers map[string]*oidcProvider
}
type providerSettings struct {
	ID       string `json:"id"`
	Issuer   string `json:"issuer"`
	ClientID string `json:"clientId"`
	Subjects string `json:"subjects"`
	Name     string `json:"name"`
}
type settings struct {
	Origin    string             `json:"origin"`
	Clients   string             `json:"clients"`
	Providers []providerSettings `json:"providers"`
}

func configured(s settings, secrets map[string]string) (*OIDCConfig, error) {
	base, err := httpsOrigin(s.Origin)
	if err != nil {
		return nil, err
	}
	cfg := &OIDCConfig{origin: base, clients: map[string]bool{base.String(): true}, providers: map[string]*oidcProvider{}}
	if len(s.Clients) > 2048 || strings.Count(s.Clients, ",") >= 16 || len(s.Providers) < 1 || len(s.Providers) > maxOIDCProviders {
		return nil, errors.New("invalid OIDC settings")
	}
	if s.Clients != "" {
		for raw := range strings.SplitSeq(s.Clients, ",") {
			u, err := httpsOrigin(strings.TrimSpace(raw))
			if err != nil {
				return nil, err
			}
			cfg.clients[u.String()] = true
		}
	}
	seen := map[string]bool{}
	for _, v := range s.Providers {
		if !oidcProviderID.MatchString(v.ID) || seen[v.ID] {
			return nil, errors.New("invalid provider ID")
		}
		seen[v.ID] = true
		u, err := httpsURL(v.Issuer)
		if err != nil || u.ForceQuery || u.RawQuery != "" {
			return nil, errors.New("issuer must be an HTTPS URL")
		}
		secret := secrets[v.ID]
		if v.ClientID == "" || len(v.ClientID) > 256 || len(secret) > 1024 || len(v.Subjects) > 1024 || len(v.Name) > 100 {
			return nil, errors.New("invalid provider settings")
		}
		subjects := map[string]bool{}
		for sub := range strings.SplitSeq(v.Subjects, ",") {
			sub = strings.TrimSpace(sub)
			if sub == "*" || len(sub) > 96 || !utf8.ValidString(sub) {
				return nil, errors.New("invalid subject ID")
			}
			if sub != "" {
				subjects[sub] = true
			}
		}
		if len(subjects) == 0 {
			return nil, errors.New("allowed subjects are required")
		}
		name := v.Name
		if name == "" {
			name = v.ID
		}
		if secret == "" {
			continue
		}
		cfg.providers[v.ID] = &oidcProvider{issuer: v.Issuer, clientID: v.ClientID, secret: secret, name: name, subjects: subjects}
	}
	return cfg, nil
}

func httpsOrigin(raw string) (*url.URL, error) {
	u, err := httpsURL(raw)
	if err != nil || (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.ForceQuery || u.RawQuery != "" {
		return nil, errors.New("invalid HTTPS origin")
	}
	u.Path = ""
	u.Host = strings.ToLower(strings.TrimSuffix(u.Host, ":443"))
	return u, nil
}

func httpsURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if len(raw) > 2048 || err != nil || u.Scheme != "https" || u.Hostname() == "" ||
		u.User != nil || strings.Contains(raw, "#") {
		return nil, errors.New("invalid HTTPS URL")
	}
	return u, nil
}
