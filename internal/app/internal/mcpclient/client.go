// Package mcpclient speaks the client side of the Model Context Protocol
// (JSON-RPC 2.0) over stdio, Streamable HTTP, and legacy HTTP+SSE. It is
// used to probe configured external MCP servers and to expose external MCP
// tools inside agents that do not take an MCP server list natively.
package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/hidden"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	protocolVersion  = "2025-06-18"
	maxResponseBody  = 4 << 20
	maxLine          = 4 << 20
	maxSSEEventBytes = 4 << 20
	maxSSEEventLines = 4096
	maxTools         = 256
	maxToolPages     = 32
	probeTimeout     = 15 * time.Second
)

// maxInFlightRequests bounds concurrent pending JSON-RPC requests per stateful
// MCP transport (stdio / SSE); variable for tests.
var maxInFlightRequests = 64

// ErrTooManyRequests indicates that a stateful MCP transport already has
// maxInFlightRequests pending calls.
var ErrTooManyRequests = errors.New("mcpclient: too many in-flight requests")

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil || a.Scheme == "" || a.Host == "" {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func originPinnedClient(base *url.URL) *http.Client {
	return &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if !sameOrigin(base, req.URL) {
				return fmt.Errorf("cross-origin redirect to %s blocked", req.URL.Host)
			}
			return nil
		},
	}
}

// ServerConfig describes one external MCP server connection.
type ServerConfig struct {
	Name      string
	Transport apppb.McpTransport
	Command   string
	Args      []string
	Env       map[string]string
	URL       string
	Headers   map[string]string
	Dir       string
}

// Tool is a tool offered by an MCP server.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// ProbeResult is the outcome of connecting to an MCP server and listing its tools.
type ProbeResult struct {
	Tools     []Tool
	ToolCount uint32
	Latency   time.Duration
}

// Probe connects to cfg, completes the MCP initialize handshake, lists tools,
// and closes the connection within probeTimeout.
func Probe(ctx context.Context, cfg ServerConfig) (ProbeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	start := time.Now()
	c, err := Connect(ctx, cfg)
	if err != nil {
		return ProbeResult{}, err
	}
	defer func() { _ = c.Close() }()
	tools, total, err := c.ListTools(ctx)
	if err != nil {
		return ProbeResult{}, err
	}
	return ProbeResult{Tools: tools, ToolCount: total, Latency: time.Since(start)}, nil
}

// ErrTransportClosed indicates that an underlying stateful MCP transport
// (stdio process or SSE stream) has terminated and cannot serve further calls.
var ErrTransportClosed = errors.New("mcpclient: transport closed")

// Client is a connected MCP session.
type Client struct {
	cfg         ServerConfig
	nextID      atomic.Int64
	call        func(ctx context.Context, id int64, method string, params any) (json.RawMessage, error)
	notify      func(ctx context.Context, method string, params any) error
	close       func() error
	dead        func() bool
	setProtocol func(string)
}

// Closed reports whether the underlying stateful transport has terminated.
func (c *Client) Closed() bool {
	if c == nil || c.dead == nil {
		return false
	}
	return c.dead()
}

// Connect opens an MCP session against cfg and completes initialize and
// notifications/initialized.
func Connect(ctx context.Context, cfg ServerConfig) (*Client, error) {
	var (
		c   *Client
		err error
	)
	switch cfg.Transport {
	case apppb.McpTransport_MCP_TRANSPORT_STDIO:
		c, err = connectStdio(ctx, cfg)
	case apppb.McpTransport_MCP_TRANSPORT_HTTP:
		c, err = connectHTTP(cfg)
	case apppb.McpTransport_MCP_TRANSPORT_SSE:
		c, err = connectSSE(ctx, cfg)
	default:
		return nil, fmt.Errorf("unsupported MCP transport %v", cfg.Transport)
	}
	if err != nil {
		return nil, err
	}
	initParams := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "vandra", "version": "1"},
	}
	initRaw, err := c.request(ctx, "initialize", initParams)
	if err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("initialize: %w", err)
	}
	if c.setProtocol != nil {
		negotiated := protocolVersion
		var initRes struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(initRaw, &initRes) == nil && strings.TrimSpace(initRes.ProtocolVersion) != "" {
			negotiated = strings.TrimSpace(initRes.ProtocolVersion)
		}
		c.setProtocol(negotiated)
	}
	if err := c.notify(ctx, "notifications/initialized", map[string]any{}); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("notifications/initialized: %w", err)
	}
	return c, nil
}

// Close closes the underlying transport and any child process.
func (c *Client) Close() error {
	if c == nil || c.close == nil {
		return nil
	}
	return c.close()
}

// ListTools fetches the server's tools across paginated cursor responses,
// returning at most maxTools entries alongside the total count reported by the
// server across visited pages.
func (c *Client) ListTools(ctx context.Context) ([]Tool, uint32, error) {
	var all []Tool
	var total uint32
	cursor := ""
	seenCursors := map[string]bool{}
	for range maxToolPages {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.request(ctx, "tools/list", params)
		if err != nil {
			return nil, 0, fmt.Errorf("tools/list: %w", err)
		}
		var res struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, 0, fmt.Errorf("tools/list: invalid response: %w", err)
		}
		total += uint32(len(res.Tools))
		if rem := maxTools - len(all); rem > 0 {
			if len(res.Tools) > rem {
				all = append(all, res.Tools[:rem]...)
			} else {
				all = append(all, res.Tools...)
			}
		}
		next := strings.TrimSpace(res.NextCursor)
		if next == "" || seenCursors[next] || len(all) >= maxTools {
			break
		}
		seenCursors[next] = true
		cursor = next
	}
	return all, total, nil
}

// CallToolRaw invokes a tool by name with JSON object arguments and returns
// the complete MCP tools/call JSON result object (preserving text, image,
// audio, resource, structuredContent, and isError fields).
func (c *Client) CallToolRaw(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) == 0 || string(bytes.TrimSpace(args)) == "null" {
		args = json.RawMessage("{}")
	}
	return c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
}

// CallTool invokes a tool by name with JSON object arguments and returns its
// textual output.
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	raw, err := c.CallToolRaw(ctx, name, args)
	if err != nil {
		return "", err
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), nil
	}
	var parts []string
	for _, block := range res.Content {
		if block.Text != "" {
			parts = append(parts, block.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" && len(raw) > 0 {
		text = string(raw)
	}
	if res.IsError {
		if text == "" {
			text = "tool returned an error"
		}
		return "", errors.New(text)
	}
	return text, nil
}

func (c *Client) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	return c.call(ctx, id, method, params)
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("JSON-RPC error %d", e.Code)
	}
	return e.Message
}

func encodeRequest(id int64, method string, params any) ([]byte, error) {
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	return json.Marshal(m)
}

func encodeNotification(method string, params any) ([]byte, error) {
	m := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		m["params"] = params
	}
	return json.Marshal(m)
}

func idEquals(raw json.RawMessage, want int64) bool {
	var n int64
	return json.Unmarshal(raw, &n) == nil && n == want
}

// --- stdio transport ---

type stdioTransport struct {
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	writeSem chan struct{}
	mu       sync.Mutex
	waiting  map[int64]chan rpcEnvelope
	done     chan struct{}
	err      error
}

func connectStdio(_ context.Context, cfg ServerConfig) (*Client, error) {
	cmd := hidden.Command(cfg.Command, cfg.Args...)
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}
	if len(cfg.Env) > 0 {
		env := append([]string{}, os.Environ()...)
		keys := make([]string, 0, len(cfg.Env))
		for k := range cfg.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			env = append(env, k+"="+cfg.Env[k])
		}
		cmd.Env = env
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// Discard child stderr so secrets printed by misconfigured servers are
	// never returned in probe/call errors and stderr cannot block the child.
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	tr := &stdioTransport{
		cmd:      cmd,
		stdin:    stdin,
		writeSem: make(chan struct{}, 1),
		waiting:  map[int64]chan rpcEnvelope{},
		done:     make(chan struct{}),
	}
	go tr.readLoop(stdout)
	return &Client{
		cfg:    cfg,
		call:   tr.call,
		notify: tr.notify,
		close:  tr.close,
		dead:   tr.closed,
	}, nil
}

func (t *stdioTransport) closed() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

func (t *stdioTransport) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var env rpcEnvelope
		if json.Unmarshal(line, &env) != nil || len(env.ID) == 0 {
			continue
		}
		var id int64
		if json.Unmarshal(env.ID, &id) != nil {
			continue
		}
		t.mu.Lock()
		ch := t.waiting[id]
		delete(t.waiting, id)
		t.mu.Unlock()
		if ch != nil {
			ch <- env
		}
	}
	err := sc.Err()
	waitErr := t.cmd.Wait()
	if err == nil {
		err = waitErr
	}
	if err == nil {
		err = io.EOF
	}
	t.mu.Lock()
	t.err = err
	for id, ch := range t.waiting {
		delete(t.waiting, id)
		close(ch)
	}
	close(t.done)
	t.mu.Unlock()
}

func (t *stdioTransport) writeLine(ctx context.Context, b []byte) error {
	select {
	case t.writeSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
		return t.err
	}
	line := append(slices.Clone(b), '\n')
	errCh := make(chan error, 1)
	go func() {
		_, err := t.stdin.Write(line)
		errCh <- err
		<-t.writeSem
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		// Close stdin and kill the non-draining child so the writer unblocks
		// and subsequent callers do not hang behind a dead pipe.
		_ = t.stdin.Close()
		if t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
		return ctx.Err()
	case <-t.done:
		return t.err
	}
}

func (t *stdioTransport) call(ctx context.Context, id int64, method string, params any) (json.RawMessage, error) {
	payload, err := encodeRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	ch := make(chan rpcEnvelope, 1)
	t.mu.Lock()
	select {
	case <-t.done:
		err := t.err
		t.mu.Unlock()
		return nil, fmt.Errorf("%w: %w", ErrTransportClosed, err)
	default:
		if len(t.waiting) >= maxInFlightRequests {
			t.mu.Unlock()
			return nil, ErrTooManyRequests
		}
		t.waiting[id] = ch
	}
	t.mu.Unlock()
	if err := t.writeLine(ctx, payload); err != nil {
		t.mu.Lock()
		delete(t.waiting, id)
		t.mu.Unlock()
		if ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %w", ErrTransportClosed, err)
		}
		return nil, err
	}
	select {
	case env, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("%w: %w", ErrTransportClosed, t.err)
		}
		if env.Error != nil {
			return nil, env.Error
		}
		return env.Result, nil
	case <-ctx.Done():
		t.mu.Lock()
		delete(t.waiting, id)
		t.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (t *stdioTransport) notify(ctx context.Context, method string, params any) error {
	payload, err := encodeNotification(method, params)
	if err != nil {
		return err
	}
	return t.writeLine(ctx, payload)
}

func (t *stdioTransport) close() error {
	_ = t.stdin.Close()
	select {
	case <-t.done:
		return nil
	case <-time.After(500 * time.Millisecond):
	}
	if t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
	<-t.done
	return nil
}

// --- Streamable HTTP transport ---

type httpTransport struct {
	client          *http.Client
	url             string
	headers         map[string]string
	mu              sync.Mutex
	sessionID       string
	protocolVersion string
}

func connectHTTP(cfg ServerConfig) (*Client, error) {
	base, err := url.Parse(cfg.URL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("invalid MCP HTTP URL %q", cfg.URL)
	}
	tr := &httpTransport{
		client:  originPinnedClient(base),
		url:     cfg.URL,
		headers: cfg.Headers,
	}
	return &Client{
		cfg:         cfg,
		call:        tr.call,
		notify:      tr.notify,
		close:       func() error { return nil },
		setProtocol: tr.setProtocol,
	}, nil
}

func (t *httpTransport) setProtocol(version string) {
	t.mu.Lock()
	t.protocolVersion = version
	t.mu.Unlock()
}

func (t *httpTransport) post(ctx context.Context, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	t.mu.Lock()
	sid := t.sessionID
	protoVer := t.protocolVersion
	t.mu.Unlock()
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
	}
	if protoVer != "" {
		req.Header.Set("MCP-Protocol-Version", protoVer)
	}
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	if got := resp.Header.Get("Mcp-Session-Id"); got != "" {
		t.mu.Lock()
		t.sessionID = got
		t.mu.Unlock()
	}
	return resp, nil
}

func (t *httpTransport) call(ctx context.Context, id int64, method string, params any) (json.RawMessage, error) {
	payload, err := encodeRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	resp, err := t.post(ctx, payload)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		detail := strings.TrimSpace(string(msg))
		if detail != "" {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, detail)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		return readSSEResponse(resp.Body, id)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxResponseBody {
		return nil, errors.New("response exceeds size limit")
	}
	var env rpcEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("invalid JSON response: %w", err)
	}
	if env.Error != nil {
		return nil, env.Error
	}
	return env.Result, nil
}

func (t *httpTransport) notify(ctx context.Context, method string, params any) error {
	payload, err := encodeNotification(method, params)
	if err != nil {
		return err
	}
	resp, err := t.post(ctx, payload)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func readSSEResponse(r io.Reader, wantID int64) (json.RawMessage, error) {
	lr := &io.LimitedReader{R: r, N: maxResponseBody + 1}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	var dataLines []string
	var eventBytes int
	flush := func() (json.RawMessage, bool, error) {
		if len(dataLines) == 0 {
			return nil, false, nil
		}
		data := strings.Join(dataLines, "\n")
		dataLines = nil
		eventBytes = 0
		var env rpcEnvelope
		if json.Unmarshal([]byte(data), &env) != nil || !idEquals(env.ID, wantID) {
			return nil, false, nil
		}
		if env.Error != nil {
			return nil, true, env.Error
		}
		return env.Result, true, nil
	}
	for sc.Scan() {
		if lr.N == 0 {
			return nil, errors.New("SSE event exceeds size limit")
		}
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			if res, ok, err := flush(); ok {
				return res, err
			}
			continue
		}
		if after, ok := strings.CutPrefix(line, "data:"); ok {
			chunk := strings.TrimSpace(after)
			if len(dataLines) >= maxSSEEventLines || eventBytes+len(chunk)+1 > maxSSEEventBytes {
				return nil, errors.New("SSE event exceeds size limit")
			}
			dataLines = append(dataLines, chunk)
			eventBytes += len(chunk) + 1
		}
	}
	if lr.N == 0 {
		return nil, errors.New("SSE event exceeds size limit")
	}
	if res, ok, err := flush(); ok {
		return res, err
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("SSE stream ended without a matching response")
}

// --- Legacy HTTP+SSE transport ---

type sseTransport struct {
	client   *http.Client
	base     *url.URL
	headers  map[string]string
	endpoint string
	cancel   context.CancelFunc
	mu       sync.Mutex
	waiting  map[int64]chan rpcEnvelope
	done     chan struct{}
	err      error
}

func connectSSE(ctx context.Context, cfg ServerConfig) (*Client, error) {
	base, err := url.Parse(cfg.URL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("invalid MCP SSE URL %q", cfg.URL)
	}
	streamCtx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, cfg.URL, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range cfg.Headers {
		req.Header.Set(k, v)
	}
	client := originPinnedClient(base)
	// Keep caller cancellation connected through HTTP error body reading so a
	// server that flushes 503 headers and stalls the body cannot block past ctx.
	stopWatch := context.AfterFunc(ctx, cancel)
	resp, err := client.Do(req)
	if err != nil {
		stopWatch()
		cancel()
		return nil, err
	}
	if resp.StatusCode >= 400 {
		msg, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		stopWatch()
		cancel()
		if ctx.Err() != nil && readErr != nil {
			return nil, fmt.Errorf("HTTP %d: %w", resp.StatusCode, ctx.Err())
		}
		detail := strings.TrimSpace(string(msg))
		if detail != "" {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, detail)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	stopWatch()
	tr := &sseTransport{
		client:  client,
		base:    base,
		headers: cfg.Headers,
		cancel:  cancel,
		waiting: map[int64]chan rpcEnvelope{},
		done:    make(chan struct{}),
	}
	endpointCh := make(chan string, 1)
	go tr.readStream(resp.Body, base, endpointCh)
	select {
	case ep := <-endpointCh:
		tr.endpoint = ep
	case <-tr.done:
		return nil, fmt.Errorf("SSE stream ended before endpoint event: %w", tr.err)
	case <-ctx.Done():
		_ = tr.close()
		return nil, ctx.Err()
	}
	return &Client{
		cfg:    cfg,
		call:   tr.call,
		notify: tr.notify,
		close:  tr.close,
		dead:   tr.closed,
	}, nil
}

func (t *sseTransport) closed() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

func (t *sseTransport) readStream(body io.ReadCloser, base *url.URL, endpointCh chan<- string) {
	defer func() { _ = body.Close() }()
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	var eventName string
	var dataLines []string
	var eventBytes int
	var streamErr error
	sentEndpoint := false
	dispatch := func() bool {
		if len(dataLines) == 0 {
			eventName = ""
			eventBytes = 0
			return true
		}
		data := strings.Join(dataLines, "\n")
		ev := eventName
		eventName = ""
		dataLines = nil
		eventBytes = 0
		if ev == "endpoint" && !sentEndpoint {
			ref, err := url.Parse(strings.TrimSpace(data))
			if err != nil {
				streamErr = fmt.Errorf("invalid SSE endpoint URL: %w", err)
				return false
			}
			resolved := base.ResolveReference(ref)
			if !sameOrigin(base, resolved) {
				streamErr = fmt.Errorf("SSE endpoint %q is cross-origin", resolved.String())
				return false
			}
			sentEndpoint = true
			endpointCh <- resolved.String()
			return true
		}
		var env rpcEnvelope
		if json.Unmarshal([]byte(data), &env) != nil || len(env.ID) == 0 {
			return true
		}
		var id int64
		if json.Unmarshal(env.ID, &id) != nil {
			return true
		}
		t.mu.Lock()
		ch := t.waiting[id]
		delete(t.waiting, id)
		t.mu.Unlock()
		if ch != nil {
			ch <- env
		}
		return true
	}
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			if !dispatch() {
				break
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "event:"):
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			chunk := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if len(dataLines) >= maxSSEEventLines || eventBytes+len(chunk)+1 > maxSSEEventBytes {
				streamErr = errors.New("SSE event exceeds size limit")
				break
			}
			dataLines = append(dataLines, chunk)
			eventBytes += len(chunk) + 1
		}
		if streamErr != nil {
			break
		}
	}
	if streamErr == nil {
		dispatch()
	}
	err := streamErr
	if err == nil {
		err = sc.Err()
	}
	if err == nil {
		err = io.EOF
	}
	t.mu.Lock()
	t.err = err
	for id, ch := range t.waiting {
		delete(t.waiting, id)
		close(ch)
	}
	close(t.done)
	t.mu.Unlock()
}

func (t *sseTransport) post(ctx context.Context, payload []byte) error {
	target, err := url.Parse(t.endpoint)
	if err != nil || !sameOrigin(t.base, target) {
		return errors.New("SSE endpoint is not on the configured origin")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		detail := strings.TrimSpace(string(msg))
		if detail != "" {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, detail)
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func (t *sseTransport) call(ctx context.Context, id int64, method string, params any) (json.RawMessage, error) {
	payload, err := encodeRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	ch := make(chan rpcEnvelope, 1)
	t.mu.Lock()
	select {
	case <-t.done:
		err := t.err
		t.mu.Unlock()
		return nil, fmt.Errorf("%w: %w", ErrTransportClosed, err)
	default:
		if len(t.waiting) >= maxInFlightRequests {
			t.mu.Unlock()
			return nil, ErrTooManyRequests
		}
		t.waiting[id] = ch
	}
	t.mu.Unlock()
	if err := t.post(ctx, payload); err != nil {
		t.mu.Lock()
		delete(t.waiting, id)
		t.mu.Unlock()
		return nil, err
	}
	select {
	case env, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("%w: %w", ErrTransportClosed, t.err)
		}
		if env.Error != nil {
			return nil, env.Error
		}
		return env.Result, nil
	case <-ctx.Done():
		t.mu.Lock()
		delete(t.waiting, id)
		t.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (t *sseTransport) notify(ctx context.Context, method string, params any) error {
	payload, err := encodeNotification(method, params)
	if err != nil {
		return err
	}
	return t.post(ctx, payload)
}

func (t *sseTransport) close() error {
	t.cancel()
	<-t.done
	return nil
}
