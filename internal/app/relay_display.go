package app

import (
	"net/url"
	"regexp"
)

// RelayHost keeps only the host and optional port for status and logs.
// The full URL can include credentials, private paths and query strings.
func RelayHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return u.Host
}

// Dial errors can quote the HTTP handshake URL instead of the WebSocket URL.
var relayURLInError = regexp.MustCompile(`(?i)(?:wss?|https?)://[^"\s]+`)

func RelayDiagnostic(message string) string {
	return relayURLInError.ReplaceAllStringFunc(message, RelayHost)
}
