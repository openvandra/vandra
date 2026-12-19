package cloudflare

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrUnhealthy is a deployed Worker that did not answer its health check
// in time.
var ErrUnhealthy = errors.New("cloudflare: the deployed Worker did not come up")

var (
	ErrHealthResponse   = errors.New("unexpected health response")
	ErrHealthDeployment = errors.New("health response came from a different deployment")
)

// awaitHealthy polls the Worker's health check at each of urls at once
// until one answers as deployment, the wait runs out or ctx ends, and
// returns the one that answered. A new Worker can take a while to answer,
// and an address that never does must not use up another's time.
func (c *client) awaitHealthy(parent context.Context, wait time.Duration, deployment string, urls ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, wait)
	defer cancel()
	type result struct {
		url string
		err error
	}
	results := make(chan result, len(urls))
	for _, url := range urls {
		go func() { results <- result{url, c.poll(ctx, url, deployment)} }()
	}
	var errs []error
	var details []string
	for range urls {
		r := <-results
		if r.err == nil {
			return r.url, nil
		}
		if u, err := url.Parse(r.url); err == nil && u.Scheme == "https" && validHost(u.Host) && u.Path == "/healthz" {
			details = append(details, u.Scheme+"://"+u.Host+u.Path+": "+healthReason(r.err))
		}
		errs = append(errs, fmt.Errorf("at %s: %w", r.url, r.err))
	}
	if err := parent.Err(); err != nil {
		return "", err
	}
	return "", &healthFailure{fmt.Errorf("%w %w", ErrUnhealthy, errors.Join(errs...)), strings.Join(details, "; ")}
}

type healthFailure struct {
	error
	detail string
}

func (e *healthFailure) Unwrap() error        { return e.error }
func (e *healthFailure) HealthDetail() string { return e.detail }

type healthStatus int

func (s healthStatus) Error() string { return fmt.Sprintf("HTTP %d", s) }

// Keep proxy credentials, redirects and response bodies out of client state.
func healthReason(err error) string {
	if status, ok := errors.AsType[healthStatus](err); ok {
		return status.Error()
	}
	if op, ok := errors.AsType[*net.OpError](err); ok && op.Op == "proxyconnect" {
		return "proxy"
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return "DNS"
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return "TLS"
	}
	if _, ok := errors.AsType[tls.RecordHeaderError](err); ok {
		return "TLS"
	}
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return "timeout"
	}
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, ErrHealthDeployment):
		return "deployment mismatch"
	case errors.Is(err, ErrHealthResponse):
		return "invalid response"
	}
	return "connection error"
}

// poll asks url until it answers as deployment or ctx ends, and returns
// the last failure.
func (c *client) poll(ctx context.Context, url, deployment string) error {
	tick := time.NewTicker(c.healthPeriod)
	defer tick.Stop()
	var last error
	for {
		got, err := c.healthy(ctx, url)
		if err == nil {
			switch {
			case got == "":
				err = ErrHealthResponse
			case got != deployment:
				err = ErrHealthDeployment
			}
		}
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			if last != nil && errors.Is(err, ctx.Err()) {
				return last
			}
			return err
		case <-tick.C:
			last = err
		}
	}
}

// healthy asks url once and returns the deployment that answered.
func (c *client) healthy(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.health.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: %w", ErrHealthResponse, healthStatus(resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	if err != nil {
		return "", err
	}
	var got struct {
		OK         bool   `json:"ok"`
		Deployment string `json:"deployment"`
	}
	if json.Unmarshal(body, &got) != nil || !got.OK {
		return "", ErrHealthResponse
	}
	return got.Deployment, nil
}
