package cloudflare

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Zone is a domain of the account's on Cloudflare, where the Worker can
// answer at a host of its own.
type Zone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

const (
	// zonePages bounds the zones listed, 50 to a page.
	zonePages = 4
	// maxHostname is a DNS name's longest.
	maxHostname = 253
)

var (
	zoneID = regexp.MustCompile(`^[0-9a-f]{32}$`)
	// hostLabel is one label of a host name, in lowercase.
	hostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// ErrHostname is a host Cloudflare would not put the Worker at, as one
	// that already has DNS records of its own.
	ErrHostname = errors.New("cloudflare: the Worker could not be put at the host")
)

// Zones lists the account's active zones, by name.
func Zones(ctx context.Context, token, account string) ([]Zone, error) {
	return newClient(token).zones(ctx, account)
}

func (c *client) zones(ctx context.Context, account string) ([]Zone, error) {
	if !accountID.MatchString(account) {
		return nil, fmt.Errorf("cloudflare: account id %q is not 32 hex digits", account)
	}
	var all []Zone
	for page := 1; page <= zonePages; page++ {
		var got []Zone
		q := url.Values{"account.id": {account}, "status": {"active"}, "per_page": {"50"}, "page": {fmt.Sprint(page)}}
		if err := c.call(ctx, "GET", "/zones?"+q.Encode(), "", nil, &got); err != nil {
			return nil, err
		}
		for _, z := range got {
			if zoneID.MatchString(z.ID) && validHost(z.Name) {
				all = append(all, z)
			}
		}
		if len(got) < 50 {
			break
		}
	}
	return all, nil
}

// validHost tells whether name is a lowercase host name of two labels or
// more.
func validHost(name string) bool {
	labels := strings.Split(name, ".")
	if len(name) > maxHostname || len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !hostLabel.MatchString(l) {
			return false
		}
	}
	return true
}

// bindHost has the Worker answer at host, in the zone whose id is zone.
func (c *client) bindHost(ctx context.Context, account, script, zone, host string) error {
	body := map[string]any{"hostname": host, "service": script, "zone_id": zone, "environment": "production"}
	err := c.callJSON(ctx, "PUT", "/accounts/"+account+"/workers/domains", body, nil)
	if err != nil && !errors.Is(err, ErrPermission) && !errors.Is(err, ErrBadToken) {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Status/100 == 4 {
			return fmt.Errorf("%w: %w", ErrHostname, err)
		}
	}
	return err
}
