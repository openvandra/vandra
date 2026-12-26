package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
	"google.golang.org/protobuf/proto"
)

const releaseNotesQuery = "node.releaseNotes"

var releaseTag = regexp.MustCompile(`^v[0-9]{1,10}\.[0-9]{1,10}\.[0-9]{1,10}$`)

type releaseNotesReader struct {
	version   string
	transport http.RoundTripper
	flights   singleflight.Group
	limiter   *rate.Limiter
	mu        sync.Mutex
	cache     []notesEntry
	retryAt   time.Time
}

type notesEntry struct {
	tag     string
	data    []byte
	expires time.Time
}

func newReleaseNotesReader(version string) *releaseNotesReader {
	if version == "" {
		version = "dev"
	}
	return &releaseNotesReader{version: version, limiter: rate.NewLimiter(rate.Every(6*time.Minute), 3)}
}

func notesUnavailable() error {
	return &state.Rejection{Code: "unavailable", Message: "could not load release notes"}
}

func (r *releaseNotesReader) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.ReadReleaseNotes
	if proto.Unmarshal(args, &q) != nil || !releaseTag.MatchString(q.GetTag()) {
		return nil, invalid("invalid release tag")
	}
	tag := q.GetTag()
	result, err, _ := r.flights.Do(tag, func() (any, error) { return r.read(ctx, tag) })
	if err != nil {
		return nil, err
	}
	return result.([]byte), nil
}

func (r *releaseNotesReader) read(ctx context.Context, tag string) ([]byte, error) {
	r.mu.Lock()
	now := time.Now()
	for i, e := range r.cache {
		if e.tag != tag {
			continue
		}
		r.cache = slices.Delete(r.cache, i, i+1)
		if now.Before(e.expires) {
			r.cache = append(r.cache, e)
			r.mu.Unlock()
			return e.data, nil
		}
		break
	}
	allowed := !now.Before(r.retryAt) && r.limiter.Allow()
	r.mu.Unlock()
	if !allowed {
		return nil, notesUnavailable()
	}

	data, err := r.fetch(ctx, tag)
	if err != nil {
		return nil, err
	}
	ttl := 12 * time.Hour
	if len(data) == 0 {
		ttl = 10 * time.Minute
	}
	r.mu.Lock()
	if len(r.cache) == 32 {
		r.cache = slices.Delete(r.cache, 0, 1)
	}
	r.cache = append(r.cache, notesEntry{tag, data, time.Now().Add(ttl)})
	r.mu.Unlock()
	return data, nil
}

func (r *releaseNotesReader) backoff(h http.Header) {
	now := time.Now()
	until, err := http.ParseTime(h.Get("Retry-After"))
	if err != nil {
		if seconds, err := strconv.ParseUint(h.Get("Retry-After"), 10, 32); err == nil {
			until = now.Add(time.Duration(seconds) * time.Second)
		}
	}
	if h.Get("X-RateLimit-Remaining") == "0" || h.Get("Retry-After") != "" {
		if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(reset, 0).After(until) {
			until = time.Unix(reset, 0)
		}
	}
	if !until.After(now) {
		until = now.Add(time.Minute)
	}
	r.mu.Lock()
	if until.After(r.retryAt) {
		r.retryAt = until
	}
	r.mu.Unlock()
}

func (r *releaseNotesReader) fetch(ctx context.Context, tag string) ([]byte, error) {
	client := http.Client{
		Transport:     r.transport,
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/repos/Bowl42/vandra-releases/releases/tags/"+tag, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "vandra/"+r.version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, nil
	case http.StatusForbidden, http.StatusTooManyRequests:
		r.backoff(resp.Header)
		return nil, notesUnavailable()
	case http.StatusOK:
	default:
		return nil, notesUnavailable()
	}
	var release struct {
		Tag  string `json:"tag_name"`
		Body string `json:"body"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 1<<20 || json.Unmarshal(data, &release) != nil || release.Tag != tag || len(release.Body) > 65536 {
		return nil, notesUnavailable()
	}
	body := strings.TrimSpace(release.Body)
	if body == "" {
		return nil, notesUnavailable()
	}
	return proto.Marshal(&apppb.ReleaseNotes{Body: body})
}
