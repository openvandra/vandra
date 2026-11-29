package cloudflare

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ErrUnhealthy is a deployed Worker that did not answer its health check
// in time.
var ErrUnhealthy = errors.New("cloudflare: the deployed Worker did not come up")

// awaitHealthy polls the Worker's health check until it answers, the wait
// runs out or ctx ends. A new Worker can take a while to answer.
func (c *client) awaitHealthy(parent context.Context, url string, wait time.Duration) error {
	ctx, cancel := context.WithTimeout(parent, wait)
	defer cancel()
	tick := time.NewTicker(c.healthPeriod)
	defer tick.Stop()
	var last error
	for {
		if last = c.healthy(ctx, url); last == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			if err := parent.Err(); err != nil {
				return err
			}
			return fmt.Errorf("%w at %s: %w", ErrUnhealthy, url, last)
		case <-tick.C:
		}
	}
}

func (c *client) healthy(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := c.health.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || !bytes.HasPrefix(body, []byte(`{"ok":true`)) {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
