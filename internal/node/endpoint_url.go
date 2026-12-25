package node

import (
	"errors"
	"net/url"

	"github.com/openvandra/keywire/go"
)

// NormalizeEndpoint converts an HTTP origin to its transport endpoint.
func NormalizeEndpoint(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("endpoint must be a URL with a host")
	}
	if u.Scheme == "https" || u.Scheme == "http" {
		if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil {
			return "", errors.New("HTTP endpoint must contain only a host and optional port")
		}
		if u.Scheme == "https" {
			u.Scheme = "wss"
		} else {
			u.Scheme = "ws"
		}
		u.Path = "/ws"
		endpoint = u.String()
	}
	if !keywire.ValidEndpoint(endpoint) {
		return "", errors.New("endpoint must be a ws or wss URL keywire accepts after conversion")
	}
	return endpoint, nil
}
