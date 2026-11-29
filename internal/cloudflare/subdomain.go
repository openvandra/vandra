package cloudflare

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
)

// subdomainAttempts bounds the names tried for a new workers.dev subdomain.
const subdomainAttempts = 5

// subdomain returns the account's workers.dev subdomain, registering one
// derived from the Network id if the account has none.
func (c *client) subdomain(ctx context.Context, account, network string) (string, error) {
	path := "/accounts/" + account + "/workers/subdomain"
	var got struct {
		Subdomain string `json:"subdomain"`
	}
	err := c.call(ctx, "GET", path, "", nil, &got)
	if err == nil && got.Subdomain != "" {
		return got.Subdomain, nil
	}
	if err != nil && !notFound(err) {
		return "", err
	}
	for i := range subdomainAttempts {
		name := "vandra-" + network[:min(8, len(network))]
		if i > 0 {
			name += "-" + randomHex(3)
		}
		err = c.callJSON(ctx, "PUT", path, map[string]string{"subdomain": name}, &got)
		if err == nil && got.Subdomain != "" {
			return got.Subdomain, nil
		}
		if err == nil {
			return name, nil
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || !apiErr.has(codeSubdomainTaken) {
			return "", err
		}
	}
	return "", fmt.Errorf("cloudflare: no free workers.dev subdomain after %d names: %w", subdomainAttempts, err)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
