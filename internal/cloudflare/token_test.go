package cloudflare

import (
	"encoding/json"
	"net/url"
	"slices"
	"testing"
)

func TestTokenURL(t *testing.T) {
	u, err := url.Parse(TokenURL("Vandra relay & more"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	var keys []Permission
	if err := json.Unmarshal([]byte(q.Get("permissionGroupKeys")), &keys); err != nil || !slices.Equal(keys, Permissions) {
		t.Fatalf("permissionGroupKeys %q: %v", q.Get("permissionGroupKeys"), err)
	}
	if u.Host != "dash.cloudflare.com" || u.Path != "/profile/api-tokens" || q.Get("accountId") != "*" || q.Get("zoneId") != "all" || q.Get("name") != "Vandra relay & more" {
		t.Fatalf("token URL %s", u)
	}
}
