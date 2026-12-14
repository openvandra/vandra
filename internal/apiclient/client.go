// Package apiclient calls a Vandra Node's HTTP API with a personal access
// token, for callers outside the Network: the vandra api and vandra mcp
// commands.
package apiclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// maxAnswer bounds an answer read from the Node.
const maxAnswer = 8 << 20

// Client calls one Node with one token.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// New is a Client of the Node at base, an https URL or an http one on
// this machine, with token: never sent to another machine in the clear.
func New(base, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" {
		return nil, errors.New("the Node's address is a URL such as https://host:7443")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && loopback(u.Hostname()):
	default:
		return nil, errors.New("the Node is reached over https, or over http on this machine")
	}
	if !strings.HasPrefix(token, "vandra_") {
		return nil, errors.New("a token starts vandra_: make one in Settings, Access tokens")
	}
	return &Client{base: u, token: token, http: &http.Client{
		Timeout: 2 * time.Minute,
		// A redirect could take the token elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func loopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// Error is a call the Node refused or failed.
type Error struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error is the refusal as it may be printed: the Node's words, which a
// terminal would otherwise take its escape sequences from, without
// control characters, and bounded.
func (e *Error) Error() string { return printable(e.Code, 64) + ": " + printable(e.Message, 1024) }

// printable is s without control characters, at most n bytes of it.
func printable(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
	for len(s) > n {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// Call calls method with request, a JSON object, and answers its answer.
// A command is sent with an idempotency key of its own: a retry of the
// same Call is not made, so the key only spares a duplicate the transport
// itself may send.
func (c *Client) Call(ctx context.Context, method string, request json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(request)) == 0 {
		request = json.RawMessage("{}")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base.String()+"/api/"+url.PathEscape(method), bytes.NewReader(request))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	var key [16]byte
	_, _ = rand.Read(key[:])
	req.Header.Set("Idempotency-Key", hex.EncodeToString(key[:]))
	return c.do(req)
}

// OpenAPI is the Node's OpenAPI document, as far as the token reaches.
func (c *Client) OpenAPI(ctx context.Context) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.String()+"/api/openapi.json", nil)
	if err != nil {
		return nil, err
	}
	return c.do(req)
}

// Events reads the events after cursor, empty for the feed's start.
func (c *Client) Events(ctx context.Context, cursor string, limit int) (json.RawMessage, error) {
	q := url.Values{}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprint(limit))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.String()+"/api/events?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	return c.do(req)
}

func (c *Client) do(req *http.Request) (json.RawMessage, error) {
	req.Header.Set("Authorization", "Bearer "+c.token)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, LocalNetworkError(err, LocalNetworkHost(c.base.Hostname()))
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxAnswer {
		return nil, errors.New("the Node's answer is too large")
	}
	if res.StatusCode != http.StatusOK {
		e := &Error{Status: res.StatusCode}
		if json.Unmarshal(b, e) != nil || e.Code == "" {
			e.Code, e.Message = "http", res.Status
		}
		return nil, e
	}
	return b, nil
}
