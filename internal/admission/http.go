package admission

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const MaxHTTPBody = 2048

// HTTPRequest contains only public browser data and the socket peer address.
// Forwarded addresses and authorization headers are deliberately excluded.
type HTTPRequest struct {
	Method     string      `json:"method"`
	URI        string      `json:"uri"`
	Host       string      `json:"host"`
	Secure     bool        `json:"secure"`
	RemoteAddr string      `json:"remote_addr"`
	Header     http.Header `json:"header"`
	Body       []byte      `json:"body"`
}

type HTTPResponse struct {
	Status int         `json:"status"`
	Header http.Header `json:"header"`
	Body   []byte      `json:"body"`
}

var requestHeaders = []string{"Origin", "Cookie", "Content-Type"}
var responseHeaders = []string{"Content-Type", "Location", "Set-Cookie", "Cache-Control", "Referrer-Policy", "Vary", "Access-Control-Allow-Origin", "Access-Control-Allow-Methods", "Access-Control-Allow-Private-Network", "Vandra-Node-Enrollment"}

func boundedHeaders(h http.Header, allowed []string) bool {
	size := 0
	for key, values := range h {
		if !slices.Contains(allowed, key) {
			return false
		}
		size += len(key)
		for _, value := range values {
			size += len(value)
			if strings.ContainsAny(value, "\r\n\x00") {
				return false
			}
		}
	}
	return size <= 3072
}

func ValidHTTPRequest(q HTTPRequest) bool {
	u, err := url.ParseRequestURI(q.URI)
	return err == nil && !u.IsAbs() && strings.HasPrefix(q.URI, "/auth/") && len(q.URI) <= 2048 && len(q.Host) <= 256 && len(q.RemoteAddr) <= 128 && len(q.Body) <= MaxHTTPBody && slices.Contains([]string{"GET", "POST", "OPTIONS"}, q.Method) && boundedHeaders(q.Header, requestHeaders)
}

// BrowserHeaders selects the small allowlist before crossing the process boundary.
func BrowserHeaders(h http.Header) http.Header {
	out := http.Header{}
	for _, name := range requestHeaders {
		if values := h.Values(name); len(values) > 0 {
			out[name] = values
		}
	}
	return out
}

func (p *Plugin) HTTP(ctx context.Context, q HTTPRequest) (HTTPResponse, error) {
	var reply HTTPResponse
	if !ValidHTTPRequest(q) {
		return reply, errors.New("admission: invalid HTTP request")
	}
	err := p.use(ctx, true, func(child *process) error {
		if p.managed.Load() && !p.active.Load() {
			return errRefused
		}
		if !slices.Contains(child.identity.Capabilities, "http") {
			return errRefused
		}
		if err := child.call(ctx, "http", q, &reply); err != nil {
			return err
		}
		if reply.Status < 200 || reply.Status > 599 || len(reply.Body) > MaxHTTPBody || !boundedHeaders(reply.Header, responseHeaders) {
			child.Close()
			return errors.New("admission: invalid HTTP response")
		}
		return nil
	})
	return reply, err
}
