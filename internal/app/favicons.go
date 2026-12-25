package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"golang.org/x/net/html"
)

const (
	// faviconPrefix starts the names of sites' icons: favicon/<host>.
	faviconPrefix = "favicon/"
	// maxFavicon bounds one icon; maxFaviconPage, the page read for where
	// its icon is.
	maxFavicon     = 256 << 10
	maxFaviconPage = 1 << 20
	// maxFavicons bounds the sites whose icons the Node keeps; past it,
	// those read longest ago go first.
	maxFavicons = 4096
	// A site's icon is read again after faviconFresh; one without, after
	// faviconMissing; one that could not be reached, after faviconFailed.
	faviconFresh   = 7 * 24 * time.Hour
	faviconMissing = 24 * time.Hour
	faviconFailed  = 10 * time.Minute
	// maxFaviconReads bounds the sites read at once; faviconTimeout, one
	// site's read, its page and icons together.
	maxFaviconReads = 4
	faviconTimeout  = 10 * time.Second
	// maxFaviconTries bounds the icons tried of one site.
	maxFaviconTries = 4
)

// faviconHost matches a site as a source names it: a host name, and a
// port if any.
var faviconHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}\.)*[a-z0-9-]{1,63}(:[0-9]{1,5})?$`)

// favicons keeps the icons of the sites conversations link to, one file
// each in dir, named by the site; an empty file is a site without one.
// Every client reads them from here, so a site is asked once, and by the
// Node, not by each device.
type favicons struct {
	// dir is where they are kept; none keeps and serves none.
	dir    func() string
	client *http.Client
	reads  chan struct{}
	now    func() time.Time

	mu      sync.Mutex
	reading map[string]*faviconRead
	// failed are the sites that could not be reached lately, and when.
	failed map[string]time.Time
}

type faviconRead struct {
	done chan struct{}
	data []byte
}

func newFavicons(dir func() string) *favicons {
	return &favicons{
		dir:     dir,
		client:  faviconClient(),
		reads:   make(chan struct{}, maxFaviconReads),
		now:     time.Now,
		reading: map[string]*faviconRead{},
		failed:  map[string]time.Time{},
	}
}

// faviconClient reads only public addresses: a site named in a
// conversation must not reach the Node's own machine or network.
func faviconClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		if ip := net.ParseIP(host); ip == nil || !publicIP(ip) {
			return errors.New("not a public address")
		}
		return nil
	}}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
			MaxIdleConns:          8,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || (req.URL.Scheme != "https" && req.URL.Scheme != "http") {
				return errors.New("redirected away")
			}
			return nil
		},
	}
}

// cgnat is the shared address space carriers and private networks use.
var cgnat = net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

func publicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !cgnat.Contains(ip)
}

// ReadBlob serves the icon of the site name names; none where the site
// has none or cannot be reached.
func (f *favicons) ReadBlob(ctx context.Context, _ keywire.Peer, name string, _ []byte) ([]byte, bool, error) {
	host := strings.TrimPrefix(name, faviconPrefix)
	dir := f.dir()
	if dir == "" || !faviconHost.MatchString(host) {
		return nil, false, nil
	}
	path := filepath.Join(dir, faviconFile(host))
	kept, keptErr := os.ReadFile(path)
	if keptErr == nil {
		if info, err := os.Stat(path); err == nil {
			fresh := faviconFresh
			if len(kept) == 0 {
				fresh = faviconMissing
			}
			if f.now().Sub(info.ModTime()) < fresh {
				return kept, len(kept) > 0, nil
			}
		}
	}
	f.mu.Lock()
	if at, ok := f.failed[host]; ok && f.now().Sub(at) < faviconFailed {
		f.mu.Unlock()
		return kept, len(kept) > 0, nil
	}
	r, ok := f.reading[host]
	if !ok {
		r = &faviconRead{done: make(chan struct{})}
		f.reading[host] = r
		// The read goes on when the reader leaves, so the next has it.
		go f.read(context.WithoutCancel(ctx), host, dir, path, kept, r)
	}
	f.mu.Unlock()
	select {
	case <-r.done:
		return r.data, len(r.data) > 0, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

func (f *favicons) read(ctx context.Context, host, dir, path string, kept []byte, r *faviconRead) {
	defer func() {
		f.mu.Lock()
		delete(f.reading, host)
		f.mu.Unlock()
		close(r.done)
	}()
	f.reads <- struct{}{}
	defer func() { <-f.reads }()
	ctx, cancel := context.WithTimeout(ctx, faviconTimeout)
	defer cancel()
	data, reached := f.fetch(ctx, host)
	if !reached {
		f.mu.Lock()
		for h, at := range f.failed {
			if f.now().Sub(at) >= faviconFailed {
				delete(f.failed, h)
			}
		}
		if len(f.failed) < maxFavicons {
			f.failed[host] = f.now()
		}
		f.mu.Unlock()
		// A site out of reach keeps the icon it had.
		r.data = kept
		return
	}
	r.data = data
	if os.MkdirAll(dir, 0o700) == nil && writeFile(dir, path, data) == nil {
		trimFavicons(dir)
	}
}

// fetch reads host's icon: those its page names, then /favicon.ico. It
// is not reached where no page of it answered.
func (f *favicons) fetch(ctx context.Context, host string) (data []byte, reached bool) {
	page, err := url.Parse("https://" + host + "/")
	if err != nil {
		return nil, true
	}
	var tries []string
	body, at, err := f.get(ctx, page.String(), maxFaviconPage)
	if at != nil {
		reached = true
		page = at
	}
	if err == nil {
		tries = iconHrefs(body, at)
	}
	tries = append(tries, page.ResolveReference(&url.URL{Path: "/favicon.ico"}).String())
	for _, try := range tries[:min(len(tries), maxFaviconTries)] {
		icon, at, err := f.get(ctx, try, maxFavicon)
		reached = reached || at != nil
		if err == nil && favicon(icon) {
			return icon, true
		}
	}
	return nil, reached
}

var errFaviconStatus = errors.New("not found")

// get reads address, at most limit bytes, and where it ended up.
func (f *favicons) get(ctx context.Context, address string, limit int64) ([]byte, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Vandra)")
	res, err := f.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		// It answered: the site is reached, this page is not there.
		return nil, res.Request.URL, errFaviconStatus
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(body)) > limit {
		return nil, res.Request.URL, errFaviconStatus
	}
	return body, res.Request.URL, nil
}

// favicon says whether data is an icon a page may show: a picture or an
// .ico, never SVG, which can carry scripts.
func favicon(data []byte) bool {
	return picture(data) != "" || bytes.HasPrefix(data, []byte{0, 0, 1, 0})
}

// iconHrefs are the icons page names, those likeliest to be small and
// sharp first, resolved against at.
func iconHrefs(page []byte, at *url.URL) []string {
	type icon struct {
		href string
		rank int
	}
	var icons []icon
	z := html.NewTokenizer(bytes.NewReader(page))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		name, attrs := z.TagName()
		if string(name) == "body" {
			break
		}
		if string(name) != "link" || !attrs {
			continue
		}
		var rel, href, kind, sizes string
		for {
			k, v, more := z.TagAttr()
			switch string(k) {
			case "rel":
				rel = strings.ToLower(string(v))
			case "href":
				href = strings.TrimSpace(string(v))
			case "type":
				kind = strings.ToLower(string(v))
			case "sizes":
				sizes = strings.ToLower(string(v))
			}
			if !more {
				break
			}
		}
		if href == "" || !slices.ContainsFunc(strings.Fields(rel), func(r string) bool {
			return r == "icon" || r == "apple-touch-icon"
		}) || kind == "image/svg+xml" || strings.HasSuffix(strings.ToLower(href), ".svg") {
			continue
		}
		u, err := at.Parse(href)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			continue
		}
		rank := 2
		switch {
		case strings.Contains(sizes, "32x32"), strings.Contains(sizes, "48x48"):
			rank = 0
		case strings.Contains(rel, "apple-touch-icon"):
			rank = 3
		case kind == "image/png":
			rank = 1
		}
		icons = append(icons, icon{u.String(), rank})
	}
	slices.SortStableFunc(icons, func(a, b icon) int { return a.rank - b.rank })
	out := make([]string, 0, len(icons))
	for _, i := range icons {
		if !slices.Contains(out, i.href) {
			out = append(out, i.href)
		}
	}
	return out
}

func faviconFile(host string) string {
	sum := sha256.Sum256([]byte(host))
	return hex.EncodeToString(sum[:16])
}

// trimFavicons lets go of the icons read longest ago past maxFavicons.
func trimFavicons(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= maxFavicons {
		return
	}
	type kept struct {
		name string
		at   time.Time
	}
	var files []kept
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			files = append(files, kept{e.Name(), info.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b kept) int { return a.at.Compare(b.at) })
	for _, k := range files[:max(0, len(files)-maxFavicons)] {
		_ = os.Remove(filepath.Join(dir, k.name))
	}
}
