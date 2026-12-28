package acpagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app/acp"
)

// mcpReconnectTimeout bounds how long BridgeMCP waits for a restarted plugin
// to re-bind its Unix MCP socket; mcpRequestTimeout bounds the end-to-end
// lifetime of one bridged request (covering reconnect, reattach wait, and tool
// execution) so a stalled endpoint cannot hold a slot indefinitely. Variables
// for tests.
var (
	mcpReconnectTimeout = 2 * time.Minute
	mcpRequestTimeout   = mcpReconnectTimeout + mcpWait + mcpCallTimeout + time.Minute
)

func tcpMCPTransport(address string) (string, *http.Transport, bool, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		return "", nil, false, errors.New("invalid ACP MCP endpoint")
	}
	return address, &http.Transport{
		Proxy:           nil,
		MaxConnsPerHost: maxMCPCalls + 2,
		DialContext:     (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
	}, false, nil
}

type inflightCall struct {
	cancel context.CancelFunc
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
	// Do not set a blanket client.Timeout here: per-call lifetimes are bounded
	// by the server's mcpCallTimeout and client cancellation, while /changes
	// sets its own poll timeout.
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("unexpected redirect") }}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	var writes sync.Mutex
	var writeErrMu sync.Mutex
	var writeErr error
	recordWriteErr := func(err error) {
		writeErrMu.Lock()
		if writeErr == nil {
			writeErr = err
		}
		writeErrMu.Unlock()
		cancel()
	}
	writeLineWith := func(b []byte, beforeWrite func()) error {
		writes.Lock()
		if beforeWrite != nil {
			beforeWrite()
		}
		_, err := out.Write(append(b, '\n'))
		writes.Unlock()
		if err != nil {
			recordWriteErr(err)
		}
		return err
	}
	writeErrorWith := func(id json.RawMessage, code int, msg string, beforeWrite func()) error {
		reply := map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": code, "message": msg}}
		if len(id) > 0 {
			reply["id"] = id
		}
		b, err := json.Marshal(reply)
		if err != nil {
			return err
		}
		return writeLineWith(b, beforeWrite)
	}
	writeError := func(id json.RawMessage, code int, msg string) error {
		return writeErrorWith(id, code, msg, nil)
	}

	var notifications sync.WaitGroup
	notifications.Add(1)
	go func() {
		defer notifications.Done()
		_ = mcpChanges(ctx, client, baseURL, token, retryable, out, &writes)
	}()

	lines := make(chan []byte, 1)
	var scanErr error
	var scanner sync.WaitGroup
	scanner.Add(1)
	go func() {
		defer scanner.Done()
		defer close(lines)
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

	slots := make(chan struct{}, maxMCPCalls)
	var inflightMu sync.Mutex
	inflight := map[string]*inflightCall{}
	var calls sync.WaitGroup
	defer func() {
		cancel()
		calls.Wait()
		notifications.Wait()
	}()

	for {
		var line []byte
		var ok bool
		select {
		case line, ok = <-lines:
			if !ok {
				cancel()
				calls.Wait()
				notifications.Wait()
				scanner.Wait()
				writeErrMu.Lock()
				werr := writeErr
				writeErrMu.Unlock()
				if werr != nil {
					return werr
				}
				return scanErr
			}
		case <-ctx.Done():
			calls.Wait()
			notifications.Wait()
			writeErrMu.Lock()
			werr := writeErr
			writeErrMu.Unlock()
			if werr != nil {
				return werr
			}
			return ctx.Err()
		}

		var msg mcpRequest
		if json.Unmarshal(line, &msg) != nil {
			_ = writeError(nil, -32700, "parse error")
			continue
		}
		if msg.Method == "notifications/cancelled" {
			var params struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			if json.Unmarshal(msg.Params, &params) == nil && len(params.RequestID) > 0 {
				key := mcpID(params.RequestID)
				inflightMu.Lock()
				entry := inflight[key]
				inflightMu.Unlock()
				if entry != nil {
					entry.cancel()
				}
			}
			continue
		}
		if len(msg.ID) == 0 || bytes.Equal(bytes.TrimSpace(msg.ID), []byte("null")) {
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = writeError(msg.ID, -32000, "too many MCP requests in flight")
			continue
		}

		reqCtx, reqCancel := context.WithCancel(ctx)
		key := mcpID(msg.ID)
		entry := &inflightCall{cancel: reqCancel}
		inflightMu.Lock()
		inflight[key] = entry
		inflightMu.Unlock()

		calls.Add(1)
		go func(id json.RawMessage, key string, entry *inflightCall, body []byte) {
			var releaseOnce sync.Once
			releaseSlot := func() { releaseOnce.Do(func() { <-slots }) }
			clearInflight := func() {
				inflightMu.Lock()
				if inflight[key] == entry {
					delete(inflight, key)
				}
				inflightMu.Unlock()
			}
			defer calls.Done()
			defer releaseSlot()
			defer reqCancel()
			defer clearInflight()

			callCtx, callCancel := context.WithTimeout(reqCtx, mcpRequestTimeout)
			defer callCancel()
			b, status, err := postMCP(callCtx, client, baseURL, token, body, retryable)
			clearInflight()
			if err != nil {
				if reqCtx.Err() != nil {
					return
				}
				_ = writeErrorWith(id, -32603, err.Error(), releaseSlot)
				return
			}
			if status == http.StatusNoContent {
				return
			}
			_ = writeLineWith(b, releaseSlot)
		}(msg.ID, key, entry, line)
	}
}

func mcpID(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) == nil && len(raw) != 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		b, _ := json.Marshal(id)
		return string(b)
	}
	var compact bytes.Buffer
	_ = json.Compact(&compact, raw)
	return compact.String()
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func isIdempotentMCPRequest(body []byte) bool {
	var msg mcpRequest
	if json.Unmarshal(body, &msg) != nil {
		return false
	}
	switch msg.Method {
	case "initialize", "ping", "tools/list":
		return true
	default:
		return false
	}
}

func postMCP(ctx context.Context, client *http.Client, baseURL, token string, body []byte, retryable bool) ([]byte, int, error) {
	idempotent := isIdempotentMCPRequest(body)
	var deadline time.Time
	backoff := 50 * time.Millisecond
	for {
		var sent atomic.Bool
		trace := &httptrace.ClientTrace{
			WroteHeaders: func() { sent.Store(true) },
			WroteRequest: func(httptrace.WroteRequestInfo) { sent.Store(true) },
		}
		req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, baseURL, bytes.NewReader(body))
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
		// Never retry a request that timed out after being sent, nor a
		// side-effecting request whose response failed ambiguously (e.g. EOF
		// or truncated body from a server write timeout) after send: only
		// pre-send failures and explicit 503 detach rejections are safe to retry.
		if sent.Load() && !errors.Is(err, errMCPDetached) {
			if isTimeout(err) {
				return nil, 0, fmt.Errorf("ACP MCP request timed out after send and was not retried; execution outcome is uncertain: %w", err)
			}
			if !idempotent {
				return nil, 0, fmt.Errorf("ACP MCP request failed after send and was not retried; execution outcome is uncertain: %w", err)
			}
		}
		if ctx.Err() != nil {
			return nil, 0, err
		}
		if !retryable && !errors.Is(err, errMCPDetached) {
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
