package agentcatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/netroute"
	"github.com/openvandra/vandra/internal/apppb"
)

// The bounds of asking for a release.
const (
	FetchTimeout = 10 * time.Second
	MaxResponse  = 1 << 20
	// BackoffMin and BackoffMax bound the wait after a failed check
	// before a source is asked again; it doubles with each failure.
	BackoffMin = 5 * time.Minute
	BackoffMax = 6 * time.Hour
	// userAgent names no person, machine or project.
	userAgent = "release-check/1"
)

// Fetcher asks official public sources for agents' newest releases. It
// sends nothing but the request for the source's URL: no account,
// path, installed version, cookie or credential. It keeps each source's
// validators to ask again conditionally, and backs off one that fails.
// The timing of checks is its caller's.
type Fetcher struct {
	// Client sends the requests; nil is a client of its own, through
	// Net's route. It must not carry a cookie jar or credentials.
	Client *http.Client
	// Net finds the route the requests take now; nil is the proxy the
	// Node's environment sets.
	Net *netroute.Detector
	// GOOS and GOARCH choose a source's platform, for a URL naming
	// "{platform}".
	GOOS, GOARCH string
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	mu      sync.Mutex
	sources map[sourceKey]*sourceState
}

type sourceKey struct {
	kind         SourceKind
	url, channel string
}

type sourceState struct {
	etag, modified string
	version        string
	err            error
	failures       int
	retry          time.Time
}

// Check asks src for its newest release, or answers from what it last
// learned while src is backing off, and compares it with installed.
func (f *Fetcher) Check(ctx context.Context, src Source, installed string) *apppb.AgentLatest {
	version, err := f.Latest(ctx, src)
	out := &apppb.AgentLatest{Version: version, CheckedMs: f.now().UnixMilli()}
	if err != nil {
		out.Problem = err.Error()
	}
	if version != "" {
		out.Newer = Newer(installed, version)
	}
	return out
}

// ErrBackingOff says a source failed recently and was not asked again.
var ErrBackingOff = errors.New("the release source failed recently; asking again later")

// Latest is src's newest release. On failure it returns the last version
// it learned, if any, with the error.
func (f *Fetcher) Latest(ctx context.Context, src Source) (string, error) {
	url, err := sourceURL(src, f.GOOS, f.GOARCH)
	if err != nil {
		return "", err
	}
	key := sourceKey{src.Kind, url, src.Channel}
	f.mu.Lock()
	if f.sources == nil {
		f.sources = map[sourceKey]*sourceState{}
	}
	st := f.sources[key]
	if st == nil {
		st = &sourceState{}
		f.sources[key] = st
	}
	if f.now().Before(st.retry) {
		version, err := st.version, st.err
		f.mu.Unlock()
		return version, fmt.Errorf("%w: %v", ErrBackingOff, err)
	}
	etag, modified, last := st.etag, st.modified, st.version
	f.mu.Unlock()

	version, newETag, newModified, err := f.fetch(ctx, src, url, etag, modified, last)

	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		st.err = err
		st.failures++
		wait := BackoffMin << min(st.failures-1, 10)
		st.retry = f.now().Add(min(wait, BackoffMax))
		return st.version, err
	}
	st.version, st.etag, st.modified = version, newETag, newModified
	st.err, st.failures, st.retry = nil, 0, time.Time{}
	return version, nil
}

// ErrUnsupported says a source publishes nothing for the Node's platform.
var ErrUnsupported = errors.New("the release source publishes nothing for this platform")

// sourceURL is the URL src is asked at on goos/goarch.
func sourceURL(src Source, goos, goarch string) (string, error) {
	url := src.URL
	if strings.Contains(url, "{platform}") {
		name, ok := src.Platforms[goos+"/"+goarch]
		if !ok {
			return "", ErrUnsupported
		}
		url = strings.ReplaceAll(url, "{platform}", name)
	}
	if !strings.HasPrefix(url, "https://") {
		return "", errors.New("the release source is not https")
	}
	return url, nil
}

func (f *Fetcher) fetch(ctx context.Context, src Source, url, etag, modified, last string) (version, newETag, newModified string, err error) {
	ctx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json, text/plain")
	if last != "" {
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		if modified != "" {
			req.Header.Set("If-Modified-Since", modified)
		}
	}
	client, route := f.HTTPClient(ctx)
	resp, err := client.Do(req)
	if err != nil {
		if f.Net != nil {
			f.Net.Forget()
		}
		return "", "", "", fmt.Errorf("asking %s for the newest release %s: %w", req.URL.Host, route, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotModified && last != "":
		return last, etag, modified, nil
	case resp.StatusCode != http.StatusOK:
		return "", "", "", fmt.Errorf("%s answered %s, asked %s", req.URL.Host, resp.Status, route)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil {
		return "", "", "", fmt.Errorf("reading the newest release: %w", err)
	}
	if len(body) > MaxResponse {
		return "", "", "", errors.New("the release source's answer is too large")
	}
	version, err = parseRelease(src, body)
	if err != nil {
		return "", "", "", err
	}
	return version, resp.Header.Get("ETag"), resp.Header.Get("Last-Modified"), nil
}

var errMalformed = errors.New("the release source's answer is malformed")

// parseRelease reads the version a source publishes: an npm dist-tags
// document's channel, a Homebrew formula's or cask's "version", or a
// vendor manifest's "version", or a manifest of the version alone.
func parseRelease(src Source, body []byte) (string, error) {
	var version string
	switch src.Kind {
	case SourceNPM:
		var tags map[string]string
		if json.Unmarshal(body, &tags) != nil {
			return "", errMalformed
		}
		version = tags[src.Channel]
	case SourceHomebrew:
		var doc struct {
			Version  string `json:"version"`
			Versions struct {
				Stable string `json:"stable"`
			} `json:"versions"`
		}
		if json.Unmarshal(body, &doc) != nil {
			return "", errMalformed
		}
		version = doc.Version
		if version == "" {
			version = doc.Versions.Stable
		}
		version, _, _ = strings.Cut(version, ",")
	case SourceManifest:
		if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 && trimmed[0] == '{' {
			var doc struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(trimmed, &doc) != nil {
				return "", errMalformed
			}
			version = doc.Version
		} else {
			version = string(trimmed)
		}
	default:
		return "", errors.New("the recipe names no release source")
	}
	if _, ok := ParseVersionString(version); !ok {
		return "", errMalformed
	}
	return version, nil
}

// HTTPClient is the client a request to an official source is sent
// with now, and the route it takes.
func (f *Fetcher) HTTPClient(ctx context.Context) (*http.Client, netroute.Route) {
	if f.Client != nil {
		return f.Client, netroute.Route{}
	}
	if f.Net == nil {
		return defaultClient, netroute.Route{}
	}
	route := f.Net.Route(ctx)
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy, t.DisableKeepAlives = route.Proxy, true
	c := *defaultClient
	c.Transport = t
	return &c, route
}

var defaultClient = &http.Client{
	Timeout:       FetchTimeout,
	CheckRedirect: checkRedirect,
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return errors.New("the release source redirected off https")
	}
	if len(via) >= 5 {
		return errors.New("the release source redirected too often")
	}
	return nil
}

func (f *Fetcher) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}
