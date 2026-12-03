package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ErrUnhealthy is a deployed Worker that did not answer its health check
// in time.
var ErrUnhealthy = errors.New("cloudflare: the deployed Worker did not come up")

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
	for range urls {
		r := <-results
		if r.err == nil {
			return r.url, nil
		}
		errs = append(errs, fmt.Errorf("at %s: %w", r.url, r.err))
	}
	if err := parent.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("%w %w", ErrUnhealthy, errors.Join(errs...))
}

// poll asks url until it answers as deployment or ctx ends, and returns
// the last failure.
func (c *client) poll(ctx context.Context, url, deployment string) error {
	tick := time.NewTicker(c.healthPeriod)
	defer tick.Stop()
	for {
		got, err := c.healthy(ctx, url)
		if err == nil && got != deployment {
			err = fmt.Errorf("answered as deployment %q, not %q", got, deployment)
		}
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-tick.C:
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
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	if err != nil {
		return "", err
	}
	var got struct {
		OK         bool   `json:"ok"`
		Deployment string `json:"deployment"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &got) != nil || !got.OK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return got.Deployment, nil
}
