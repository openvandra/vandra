package main

import (
	"encoding/json"
	"net/url"
)

// appKey is the identity `vandra app-key` gives this app, held only in
// memory, and the Node's address.
type appKey struct {
	PKCS8   string `json:"pkcs8"`
	Public  string `json:"public"`
	Network string `json:"network"`
	Node    string `json:"node"`
	URL     string `json:"url"`
	// Records are the roster records, base64, that admit the key.
	Records []string `json:"records"`
}

// parseAppKey reads what `vandra app-key` printed: a key for a Node served
// over plain http on a host, with no fragment.
func parseAppKey(b []byte) (appKey, bool) {
	var k appKey
	if json.Unmarshal(b, &k) != nil || k.PKCS8 == "" || k.Public == "" {
		return appKey{}, false
	}
	u, err := url.Parse(k.URL)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.Fragment != "" {
		return appKey{}, false
	}
	return k, true
}

// origin is the Node's scheme://host:port.
func (k appKey) origin() string {
	u, _ := url.Parse(k.URL)
	return u.Scheme + "://" + u.Host
}

// device is what the page asks for as "deviceKey".
func (k appKey) device() map[string]any {
	return map[string]any{"pkcs8": k.PKCS8, "public": k.Public, "network": k.Network, "node": k.Node, "records": k.Records}
}
