package agentcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// OfficialRegistry is npm's own registry, where the newest releases are
// learned: a mirror, such as npmmirror.com, can lag it by hours.
const OfficialRegistry = "https://registry.npmjs.org/"

// ErrNoRelease says a registry answered that it has no such release.
var ErrNoRelease = errors.New("the registry does not have that release")

// Official says registry is npm's own, as npm names it.
func Official(registry string) bool {
	u, err := url.Parse(strings.TrimSpace(registry))
	return err == nil && strings.EqualFold(u.Hostname(), "registry.npmjs.org")
}

// HasRelease asks the npm registry at base whether it publishes version
// of pkg: nil if it does, ErrNoRelease if it answers it does not, and
// another error if it would not say, as one that wants a login.
func (f *Fetcher) HasRelease(ctx context.Context, base, pkg, version string) error {
	_, err := f.registryGet(ctx, base, escapePackage(pkg)+"/"+url.PathEscape(version))
	return err
}

// RegistryTag is the release dist-tag tag of pkg names at the npm
// registry at base, such as its "latest".
func (f *Fetcher) RegistryTag(ctx context.Context, base, pkg, tag string) (string, error) {
	body, err := f.registryGet(ctx, base, "-/package/"+escapePackage(pkg)+"/dist-tags")
	if err != nil {
		return "", err
	}
	var tags map[string]string
	if json.Unmarshal(body, &tags) != nil {
		return "", errMalformed
	}
	if _, ok := ParseVersionString(tags[tag]); !ok {
		return "", errMalformed
	}
	return tags[tag], nil
}

func (f *Fetcher) registryGet(ctx context.Context, base, path string) ([]byte, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("the npm registry %q is not a URL", base)
	}
	ctx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(u.String(), "/")+"/"+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	client, route := f.HTTPClient(ctx)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s did not answer, asked %s: %w", u.Host, route, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrNoRelease
	default:
		return nil, fmt.Errorf("%s answered %s", u.Host, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxResponse {
		return nil, errors.New("the registry's answer is too large")
	}
	return body, nil
}

// NPMPackage is the package an npm source is the dist-tags of, "" for
// another source.
func (s Source) NPMPackage() string {
	if s.Kind != SourceNPM {
		return ""
	}
	_, rest, ok := strings.Cut(s.URL, "/-/package/")
	if !ok {
		return ""
	}
	pkg, ok := strings.CutSuffix(rest, "/dist-tags")
	if !ok {
		return ""
	}
	return pkg
}

// escapePackage is a package's name in a registry's path: a scope's
// slash escaped, as npm sends it.
func escapePackage(pkg string) string {
	return strings.Replace(url.PathEscape(pkg), "%2F", "%2f", 1)
}
