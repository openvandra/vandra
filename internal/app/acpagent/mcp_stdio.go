package acpagent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/acp"
)

// mcpReconnectTimeout bounds how long BridgeMCP waits for a restarted plugin
// to re-bind its Unix MCP socket; a variable for tests.
var mcpReconnectTimeout = 2 * time.Minute

func tcpMCPTransport(address string) (string, *http.Transport, bool, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		return "", nil, false, errors.New("invalid ACP MCP endpoint")
	}
	return address, &http.Transport{Proxy: nil, MaxConnsPerHost: 2}, false, nil
}

// BridgeMCP forwards the stdio transport to the session endpoint. It is
// independent of the transport the ACP agent advertises to its client.
func BridgeMCP(ctx context.Context, in io.Reader, out io.Writer) error {
	address, token := os.Getenv("VANDRA_ACP_MCP_ADDRESS"), os.Getenv("VANDRA_ACP_MCP_TOKEN")
	if token == "" {
		return errors.New("invalid ACP MCP endpoint")
	}
	baseURL, tr, retryable, err := mcpTransport(address)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Minute, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("unexpected redirect") }}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	var writes sync.Mutex
	var notifications sync.WaitGroup
	notifications.Add(1)
	go func() {
		defer notifications.Done()
		_ = mcpChanges(ctx, client, baseURL, token, retryable, out, &writes)
	}()
	defer func() { cancel(); notifications.Wait() }()

	lines := make(chan []byte, 1)
	var scanErr error
	var scanner sync.WaitGroup
	scanner.Add(1)
	go func() {
		defer scanner.Done()
		defer close(lines)
		defer cancel()
		scan := bufio.NewScanner(in)
		scan.Buffer(make([]byte, 4096), acp.MaxMessage)
		for scan.Scan() {
			line := bytes.Clone(scan.Bytes())
			select {
			case lines <- line:
			case <-ctx.Done():
				return
			}
		}
		scanErr = scan.Err()
	}()

	for line := range lines {
		b, status, err := postMCP(ctx, client, baseURL, token, line, retryable)
		if err != nil {
			cancel()
			return err
		}
		if status == http.StatusNoContent {
			continue
		}
		writes.Lock()
		_, err = out.Write(append(b, '\n'))
		writes.Unlock()
		if err != nil {
			cancel()
			return err
		}
	}
	scanner.Wait()
	return scanErr
}

func postMCP(ctx context.Context, client *http.Client, baseURL, token string, body []byte, retryable bool) ([]byte, int, error) {
	var deadline time.Time
	backoff := 50 * time.Millisecond
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL, bytes.NewReader(body))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err == nil {
			b, rerr := io.ReadAll(io.LimitReader(resp.Body, acp.MaxMessage+1))
			_ = resp.Body.Close()
			if rerr == nil {
				if resp.StatusCode == http.StatusNoContent {
					return nil, http.StatusNoContent, nil
				}
				if resp.StatusCode == http.StatusOK && len(b) <= acp.MaxMessage {
					return b, http.StatusOK, nil
				}
				if resp.StatusCode != http.StatusServiceUnavailable {
					return nil, resp.StatusCode, errors.New("ACP MCP request refused")
				}
				err = errMCPDetached
			} else {
				err = rerr
			}
		}
		if ctx.Err() != nil || (!retryable && !errors.Is(err, errMCPDetached)) {
			return nil, 0, err
		}
		if !sleepRetry(ctx, &deadline, &backoff) {
			return nil, 0, err
		}
	}
}

func sleepRetry(ctx context.Context, deadline *time.Time, backoff *time.Duration) bool {
	if deadline.IsZero() {
		*deadline = time.Now().Add(mcpReconnectTimeout)
	}
	rem := time.Until(*deadline)
	if rem <= 0 {
		return false
	}
	wait := min(*backoff, rem)
	*backoff = min(*backoff*2, 500*time.Millisecond)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
