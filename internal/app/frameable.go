package app

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	browserFrameableQuery = "browser.frameable"
	// frameableWait bounds asking a site.
	frameableWait = 5 * time.Second
	// maxRedirects bounds the redirects followed asking.
	maxRedirects = 5
)

var frameableClient = &http.Client{
	Timeout: frameableWait,
	CheckRedirect: func(_ *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

type browserFrameable struct{}

func (browserFrameable) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, errNotDevice
	}
	var q apppb.BrowserFrameable
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed browser.frameable query")
	}
	address, err := webURL(q.GetUrl())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.BrowserFrameability{Frameable: frameable(ctx, address)})
}

// frameable says whether address lets another site's page show it in a
// frame; one that cannot be asked is taken to.
func frameable(ctx context.Context, address string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return true
	}
	res, err := frameableClient.Do(req)
	if err != nil {
		return true
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.CopyN(io.Discard, res.Body, 4<<10)
	return framedBy(res.Header)
}

// framedBy says whether headers let another site frame the page.
func framedBy(h http.Header) bool {
	for _, v := range h.Values("X-Frame-Options") {
		switch strings.ToUpper(strings.TrimSpace(v)) {
		case "DENY", "SAMEORIGIN":
			return false
		}
	}
	for _, csp := range h.Values("Content-Security-Policy") {
		for _, directive := range strings.Split(csp, ";") {
			f := strings.Fields(directive)
			if len(f) == 0 || !strings.EqualFold(f[0], "frame-ancestors") {
				continue
			}
			for _, source := range f[1:] {
				if source == "*" || source == "https:" || source == "http:" {
					return true
				}
			}
			return false
		}
	}
	return true
}
