package cloudflare

import (
	"encoding/json"
	"net/url"
	"strings"
)

// Permission is one permission group a token needs, keyed as the
// dashboard's token templates name it.
type Permission struct {
	Key  string `json:"key"`
	Type string `json:"type"`
}

// Permissions are what Deploy, Remove, Inspect and Zones need: listing
// accounts and zones, and writing scripts, the account's workers.dev
// subdomain and a Worker's hosts.
var Permissions = []Permission{
	{Key: "account_settings", Type: "read"},
	{Key: "workers_scripts", Type: "edit"},
	{Key: "zone", Type: "read"},
}

// TokenURL opens the dashboard's form for a new user API token named name,
// filled in with Permissions over all the user's accounts.
func TokenURL(name string) string {
	keys, _ := json.Marshal(Permissions)
	return "https://dash.cloudflare.com/profile/api-tokens?permissionGroupKeys=" + escape(string(keys)) +
		"&accountId=%2A&zoneId=all&name=" + escape(name)
}

func escape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
