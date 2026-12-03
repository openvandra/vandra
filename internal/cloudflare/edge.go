package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	// edgeName is a name Cloudflare has long served. Its addresses are
	// Cloudflare's edge, which answers there for every host it serves.
	edgeName = "workers.dev"
	// dohURL is Cloudflare's DNS over HTTPS, at an address rather than a
	// name that would need looking up first.
	dohURL = "https://1.1.1.1/dns-query"
	// maxDNSAnswer bounds the DNS answer read.
	maxDNSAnswer = 64 << 10
)

// edge finds Cloudflare's edge once per client.
type edge struct {
	once  sync.Once
	addrs []string
}

// healthClient reaches a Worker on Cloudflare's edge at addresses looked
// up over HTTPS, for edgeName rather than the Worker's own host: a
// resolver giving wrong answers for workers.dev cannot misdirect it, and
// a host just made is never looked up, for a resolver to remember as
// missing for half an hour. Where the edge cannot be found it dials as
// usual, and a request this machine sends through a proxy goes to the
// proxy, which looks the host up itself.
func (c *client) healthClient() *http.Client {
	proxied := http.DefaultTransport.(*http.Transport).Clone()
	if c.proxy != nil {
		proxied.Proxy = c.proxy
	}
	pinned := proxied.Clone()
	pinned.Proxy = nil
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	pinned.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		addrs := c.edgeAddrs(ctx)
		if len(addrs) == 0 {
			return dialer.DialContext(ctx, network, addr)
		}
		var last error
		for _, ip := range addrs {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip, port))
			if err == nil {
				return conn, nil
			}
			last = err
		}
		return nil, last
	}
	return &http.Client{Transport: edgeTransport{proxied: proxied, pinned: pinned}, Timeout: 30 * time.Second}
}

// edgeTransport sends a request through the proxy that carries it, if
// any, and any other to Cloudflare's edge.
type edgeTransport struct {
	proxied, pinned *http.Transport
}

func (t edgeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if p, err := t.proxied.Proxy(req); err != nil || p != nil {
		return t.proxied.RoundTrip(req)
	}
	return t.pinned.RoundTrip(req)
}

func (c *client) edgeAddrs(ctx context.Context) []string {
	c.edge.once.Do(func() {
		lookup := c.lookupEdge
		if lookup == nil {
			lookup = lookupOverHTTPS
		}
		c.edge.addrs, _ = lookup(ctx, edgeName)
	})
	return c.edge.addrs
}

// lookupOverHTTPS returns name's IPv4 addresses from dohURL.
func lookupOverHTTPS(ctx context.Context, name string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", dohURL+"?type=A&name="+url.QueryEscape(name), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var answer struct {
		Status int `json:"Status"`
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxDNSAnswer)).Decode(&answer); err != nil {
		return nil, err
	}
	var addrs []string
	for _, a := range answer.Answer {
		if ip := net.ParseIP(a.Data); a.Type == 1 && ip != nil && ip.To4() != nil {
			addrs = append(addrs, a.Data)
		}
	}
	if len(addrs) == 0 {
		return nil, errors.New("cloudflare: no edge addresses")
	}
	return addrs, nil
}
