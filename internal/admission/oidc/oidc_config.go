package oidc

import (
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	oidcEnvPrefix    = "VANDRA_OIDC_PROVIDERS_"
	oidcOriginEnv    = "VANDRA_OIDC_ORIGIN"
	oidcClientsEnv   = "VANDRA_OIDC_CLIENT_ORIGINS"
	maxOIDCProviders = 8
)

var oidcProviderID = regexp.MustCompile("^[A-Za-z][A-Za-z0-9]{0,23}$")

type OIDCConfig struct {
	origin    *url.URL
	clients   map[string]bool
	providers map[string]*oidcProvider
}

func oidcFromEnv(env []string, log *slog.Logger) *OIDCConfig {
	settings := map[string]map[string]string{}
	var origin, clients string
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		key = strings.ToUpper(key)
		switch key {
		case oidcOriginEnv:
			origin = strings.TrimSpace(value)
			continue
		case oidcClientsEnv:
			clients = strings.TrimSpace(value)
			continue
		}
		rest, ok := strings.CutPrefix(key, oidcEnvPrefix)
		if !ok {
			continue
		}
		id, field, ok := strings.Cut(rest, "_")
		if !ok || !oidcProviderID.MatchString(id) {
			log.Warn("invalid OIDC provider key")
			return nil
		}
		id = strings.ToLower(id)
		if settings[id] == nil {
			if len(settings) >= maxOIDCProviders {
				log.Warn("too many OIDC providers")
				return nil
			}
			settings[id] = map[string]string{}
		}
		switch field {
		case "ISSUER", "CLIENT_ID", "CLIENT_SECRET", "CLIENT_SECRET_FILE", "SUBJECTS", "DISPLAY_NAME":
			settings[id][field] = strings.TrimSpace(value)
		default:
			log.Warn("unknown OIDC provider setting", "provider", id)
			return nil
		}
	}
	if len(settings) == 0 {
		return nil
	}
	base, err := httpsOrigin(origin)
	if err != nil {
		log.Warn("OIDC requires an HTTPS origin", "setting", oidcOriginEnv)
		return nil
	}
	cfg := &OIDCConfig{origin: base, clients: map[string]bool{base.String(): true}, providers: make(map[string]*oidcProvider, len(settings))}
	if len(clients) > 4096 || strings.Count(clients, ",") >= 16 {
		log.Warn("too many OIDC client origins", "setting", oidcClientsEnv)
		return nil
	}
	if clients != "" {
		for raw := range strings.SplitSeq(clients, ",") {
			client, err := httpsOrigin(strings.TrimSpace(raw))
			if err != nil {
				log.Warn("invalid OIDC client origin", "setting", oidcClientsEnv)
				return nil
			}
			cfg.clients[client.String()] = true
		}
	}
	for id, fields := range settings {
		provider, err := oidcProviderFromEnv(id, fields)
		if err != nil {
			log.Warn("OIDC provider disabled", "provider", id, "reason", err.Error())
			return nil
		}
		cfg.providers[id] = provider
	}
	if len(cfg.providers) == 0 {
		return nil
	}
	return cfg
}

func oidcProviderFromEnv(id string, fields map[string]string) (*oidcProvider, error) {
	issuer := fields["ISSUER"]
	if u, err := httpsURL(issuer); err != nil || u.ForceQuery || u.RawQuery != "" {
		return nil, errors.New("ISSUER must be an HTTPS URL")
	}
	clientID := fields["CLIENT_ID"]
	if clientID == "" || len(clientID) > 256 {
		return nil, errors.New("invalid CLIENT_ID")
	}
	secret, filename := fields["CLIENT_SECRET"], fields["CLIENT_SECRET_FILE"]
	if secret != "" && filename != "" {
		return nil, errors.New("set either CLIENT_SECRET or CLIENT_SECRET_FILE")
	}
	if filename != "" {
		f, err := os.Open(filename)
		if err != nil {
			return nil, errors.New("cannot open CLIENT_SECRET_FILE")
		}
		defer func() { _ = f.Close() }()
		data, err := io.ReadAll(io.LimitReader(f, 4097))
		if err != nil || len(data) > 4096 {
			return nil, errors.New("cannot read CLIENT_SECRET_FILE")
		}
		secret = strings.TrimSpace(string(data))
	}
	if secret == "" || len(secret) > 4096 {
		return nil, errors.New("invalid client secret")
	}
	if len(fields["SUBJECTS"]) > 8192 {
		return nil, errors.New("SUBJECTS is too long")
	}
	subjects := map[string]bool{}
	for subject := range strings.SplitSeq(fields["SUBJECTS"], ",") {
		subject = strings.TrimSpace(subject)
		if subject == "*" || len(subject) > 96 || !utf8.ValidString(subject) {
			return nil, errors.New("invalid subject ID")
		}
		if subject != "" {
			subjects[subject] = true
		}
	}
	if len(subjects) == 0 {
		return nil, errors.New("SUBJECTS must list allowed subject IDs")
	}
	name := fields["DISPLAY_NAME"]
	if name == "" {
		name = id
	}
	if len(name) > 100 || !utf8.ValidString(name) {
		return nil, errors.New("DISPLAY_NAME is too long")
	}
	return &oidcProvider{issuer: issuer, clientID: clientID, secret: secret, name: name, subjects: subjects}, nil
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
