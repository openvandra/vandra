package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	apiBase = "https://api.cloudflare.com/client/v4"
	// The account's script list is the largest response read.
	maxResponse = 4 << 20
)

// client calls the Cloudflare API with one token. The token goes only into
// the Authorization header and is scrubbed from anything Cloudflare echoes.
type client struct {
	api    string
	http   *http.Client
	token  string
	module []byte
	// healthURL is where the deployed Worker answers health checks, and
	// health what asks it.
	healthURL  func(script, subdomain string) string
	hostURL    func(host string) string
	health     *http.Client
	edge       edge
	lookupEdge func(ctx context.Context, name string) ([]string, error)
	// proxy picks the proxy for a health check; nil for the environment's.
	proxy      func(*http.Request) (*url.URL, error)
	healthWait time.Duration
	// hostWait is how long a Worker at a host of its own may take to
	// answer: Cloudflare issues the host a certificate first.
	hostWait     time.Duration
	healthPeriod time.Duration
	// inspectWait bounds the health checks an inspection makes.
	inspectWait time.Duration
}

func newClient(token string) *client {
	c := &client{
		api:          apiBase,
		http:         &http.Client{Timeout: 2 * time.Minute},
		token:        token,
		module:       bundle,
		healthURL:    workersDevURL("https", "/healthz"),
		hostURL:      func(host string) string { return "https://" + host + "/healthz" },
		healthWait:   3 * time.Minute,
		hostWait:     2 * time.Minute,
		healthPeriod: 3 * time.Second,
		inspectWait:  15 * time.Second,
	}
	c.health = c.healthClient()
	return c
}

func workersDevURL(scheme, path string) func(script, subdomain string) string {
	return func(script, subdomain string) string {
		return scheme + "://" + script + "." + subdomain + ".workers.dev" + path
	}
}

type envelope struct {
	Success bool            `json:"success"`
	Errors  []Message       `json:"errors"`
	Result  json.RawMessage `json:"result"`
}

// call sends a request and decodes the envelope's result into out, if
// given. A failed call returns an *APIError.
func (c *client) call(ctx context.Context, method, path, contentType string, body []byte, out any) error {
	if c.token == "" {
		return ErrBadToken
	}
	req, err := http.NewRequestWithContext(ctx, method, c.api+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("cloudflare: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return fmt.Errorf("cloudflare: %s %s: %w", method, path, err)
	}
	if len(raw) > maxResponse {
		return fmt.Errorf("cloudflare: %s %s: response over %d bytes", method, path, maxResponse)
	}
	var env envelope
	decodeErr := json.Unmarshal(raw, &env)
	if resp.StatusCode/100 != 2 || decodeErr != nil || !env.Success {
		apiErr := &APIError{Method: method, Path: path, Status: resp.StatusCode, Errors: env.Errors}
		for i := range apiErr.Errors {
			apiErr.Errors[i].Message = c.scrub(apiErr.Errors[i].Message)
		}
		return apiErr
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return fmt.Errorf("cloudflare: %s %s: decode result: %w", method, path, err)
	}
	return nil
}

func (c *client) callJSON(ctx context.Context, method, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return c.call(ctx, method, path, "application/json", body, out)
}

func (c *client) scrub(s string) string {
	return strings.ReplaceAll(s, c.token, "[token]")
}

// Message is one error Cloudflare reports.
type Message struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// APIError is a call Cloudflare refused or failed.
type APIError struct {
	Method string
	Path   string
	Status int
	Errors []Message
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "cloudflare: %s %s: HTTP %d", e.Method, e.Path, e.Status)
	for _, m := range e.Errors {
		fmt.Fprintf(&b, "; %d: %s", m.Code, m.Message)
	}
	return b.String()
}

// Is makes a refused permission match ErrPermission and a rejected token
// ErrBadToken.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrPermission:
		return e.Status == http.StatusForbidden || e.has(codeAuthentication)
	case ErrBadToken:
		return e.Status == http.StatusUnauthorized || e.has(codeInvalidToken)
	}
	return false
}

func (e *APIError) has(code int) bool {
	for _, m := range e.Errors {
		if m.Code == code {
			return true
		}
	}
	return false
}

// Error codes Cloudflare returns, as wrangler handles them.
const (
	codeInvalidToken   = 1000
	codeAuthentication = 10000
	codeNotFound       = 10007
	codeSubdomainTaken = 10031
)

func notFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.has(codeNotFound))
}

var (
	// ErrBadToken is a token Cloudflare does not accept.
	ErrBadToken = errors.New("cloudflare: the API token is not valid")
	// ErrPermission is a token that lacks a permission a call needs.
	ErrPermission = errors.New("cloudflare: the API token lacks a needed permission")
)
