package mcpclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestSSECrossOriginEndpointReceivesNoCredentials(t *testing.T) {
	var secondHits atomic.Int32
	var leakedAuth atomic.Value
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondHits.Add(1)
		leakedAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer second.Close()

	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprintf(w, "event: endpoint\ndata: %s/messages\n\n", second.URL)
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer first.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := Connect(ctx, ServerConfig{
		Name:      "sse-cross",
		Transport: apppb.McpTransport_MCP_TRANSPORT_SSE,
		URL:       first.URL + "/sse",
		Headers:   map[string]string{"Authorization": "Bearer super-secret"},
	})
	if err == nil {
		_ = cl.Close()
		t.Fatal("expected cross-origin SSE endpoint to be rejected")
	}
	if !strings.Contains(err.Error(), "cross-origin") {
		t.Fatalf("unexpected error: %v", err)
	}
	if secondHits.Load() != 0 {
		t.Fatalf("second origin received %d requests (auth=%v), want 0", secondHits.Load(), leakedAuth.Load())
	}
}

func TestCrossOriginRedirectsBlockedWithoutForwardingCredentials(t *testing.T) {
	var secondHits atomic.Int32
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer second.Close()

	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer first.Close()

	for _, tc := range []struct {
		name      string
		transport apppb.McpTransport
	}{
		{"http", apppb.McpTransport_MCP_TRANSPORT_HTTP},
		{"sse", apppb.McpTransport_MCP_TRANSPORT_SSE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cl, err := Connect(ctx, ServerConfig{
				Name:      tc.name,
				Transport: tc.transport,
				URL:       first.URL,
				Headers:   map[string]string{"Authorization": "Bearer super-secret"},
			})
			if err == nil {
				_ = cl.Close()
				t.Fatal("expected cross-origin redirect to be rejected")
			}
			if !strings.Contains(err.Error(), "cross-origin redirect") {
				t.Fatalf("unexpected error: %v", err)
			}
			if secondHits.Load() != 0 {
				t.Fatalf("second origin received %d requests, want 0", secondHits.Load())
			}
		})
	}
}

func TestSSEEventOverflowClosesStreamAndFailsPendingRequests(t *testing.T) {
	t.Run("legacy SSE line limit", func(t *testing.T) {
		initCh := make(chan json.RawMessage, 1)
		listCh := make(chan struct{}, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				w.WriteHeader(http.StatusAccepted)
				switch req.Method {
				case "initialize":
					select {
					case initCh <- req.ID:
					default:
					}
				case "tools/list":
					select {
					case listCh <- struct{}{}:
					default:
					}
				}
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "event: endpoint\ndata: /msg\n\n")
			flusher.Flush()
			// Answer initialize only after the matching POST arrives.
			var initID json.RawMessage
			select {
			case initID = <-initCh:
			case <-r.Context().Done():
				return
			}
			_, _ = fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{}}}\n\n", initID)
			flusher.Flush()
			// Trigger overflow only after the tools/list POST arrives.
			select {
			case <-listCh:
			case <-r.Context().Done():
				return
			}
			// Send more than maxSSEEventLines data lines without a blank line.
			for range maxSSEEventLines + 5 {
				_, _ = fmt.Fprint(w, "data: x\n")
			}
			flusher.Flush()
			<-r.Context().Done()
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cl, err := Connect(ctx, ServerConfig{
			Name:      "sse-overflow",
			Transport: apppb.McpTransport_MCP_TRANSPORT_SSE,
			URL:       srv.URL + "/sse",
		})
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer func() { _ = cl.Close() }()

		_, _, err = cl.ListTools(ctx)
		if err == nil || !strings.Contains(err.Error(), "size limit") {
			t.Fatalf("ListTools err = %v, want size limit error", err)
		}
	})

	t.Run("streamable HTTP SSE byte limit", func(t *testing.T) {
		var b strings.Builder
		chunk := strings.Repeat("a", 64<<10)
		for range (maxSSEEventBytes / (64 << 10)) + 2 {
			b.WriteString("data: ")
			b.WriteString(chunk)
			b.WriteByte('\n')
		}
		_, err := readSSEResponse(strings.NewReader(b.String()), 1)
		if err == nil || !strings.Contains(err.Error(), "size limit") {
			t.Fatalf("readSSEResponse err = %v, want size limit error", err)
		}
	})
}

func TestSSEConnectCancelsStalledErrorBody(t *testing.T) {
	headersFlushed := make(chan struct{})
	serverCanceled := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(headersFlushed)
		<-r.Context().Done()
		close(serverCanceled)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	cl, err := Connect(ctx, ServerConfig{
		Name:      "sse-stalled-503",
		Transport: apppb.McpTransport_MCP_TRANSPORT_SSE,
		URL:       srv.URL + "/sse",
	})
	elapsed := time.Since(start)
	if err == nil {
		_ = cl.Close()
		t.Fatal("expected error for stalled 503 response")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Connect blocked past deadline (%v)", elapsed)
	}
	select {
	case <-headersFlushed:
	default:
		t.Fatal("server never flushed 503 headers")
	}
	select {
	case <-serverCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("server handler context was not canceled")
	}
}

func TestHelperStdioStall(t *testing.T) {
	if os.Getenv("VANDRA_MCPCLIENT_STALL_HELPER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	if sc.Scan() {
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(sc.Bytes(), &req)
		_, _ = fmt.Fprintf(os.Stdout, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{}}}\n", req.ID)
	}
	// Stop reading stdin completely so large writes block on the pipe buffer.
	time.Sleep(time.Hour)
}

func TestStdioStalledWriteCancelsOnContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := Connect(ctx, ServerConfig{
		Name:      "stalled",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestHelperStdioStall$"},
		Env:       map[string]string{"VANDRA_MCPCLIENT_STALL_HELPER": "1"},
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = cl.Close() }()

	// Payload well above typical OS pipe buffers (64 KiB - 256 KiB).
	big := json.RawMessage(fmt.Sprintf(`{"blob":%q}`, strings.Repeat("z", 1<<20)))
	callCtx, callCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer callCancel()
	start := time.Now()
	_, err = cl.CallTool(callCtx, "echo", big)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled CallTool err = %v, want DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("stalled CallTool took %v, expected prompt cancellation", elapsed)
	}

	// Subsequent caller must not hang behind the dead writer.
	nextCtx, nextCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer nextCancel()
	if _, err := cl.CallTool(nextCtx, "echo", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected follow-up call on broken transport to fail")
	}
}

func TestHTTPProtocolVersionPaginationAndRawContent(t *testing.T) {
	var seenHeaders []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cursor string `json:"cursor"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		if req.Method != "initialize" {
			seenHeaders = append(seenHeaders, req.Method+":"+r.Header.Get("MCP-Protocol-Version"))
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-03-26","capabilities":{}}}`, req.ID)
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			if req.Params.Cursor == "" {
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"t1"}],"nextCursor":"p2"}}`, req.ID)
			} else {
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"t2"}]}}`, req.ID)
			}
		case "tools/call":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"caption"},{"type":"image","data":"AAAA","mimeType":"image/png"}]}}`, req.ID)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := Connect(ctx, ServerConfig{
		Name:      "http-proto",
		Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP,
		URL:       srv.URL,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = cl.Close() }()

	tools, total, err := cl.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if total != 2 || len(tools) != 2 || tools[0].Name != "t1" || tools[1].Name != "t2" {
		t.Fatalf("paginated tools = %+v (total=%d), want [t1 t2]", tools, total)
	}

	raw, err := cl.CallToolRaw(ctx, "t1", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("CallToolRaw: %v", err)
	}
	if !strings.Contains(string(raw), `"type":"image"`) || !strings.Contains(string(raw), `"caption"`) {
		t.Fatalf("CallToolRaw lost non-text content: %s", raw)
	}

	for _, want := range []string{
		"notifications/initialized:2025-03-26",
		"tools/list:2025-03-26",
		"tools/call:2025-03-26",
	} {
		found := false
		for _, got := range seenHeaders {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing negotiated MCP-Protocol-Version header %q in %v", want, seenHeaders)
		}
	}
}

func TestHelperStdioStderrLeak(t *testing.T) {
	if os.Getenv("VANDRA_MCPCLIENT_STDERR_HELPER") != "1" {
		return
	}
	_, _ = fmt.Fprintln(os.Stderr, "SECRET_TOKEN=top-secret-value")
	os.Exit(1)
}

func TestProbeOmitsStdioStderrFromErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := Probe(ctx, ServerConfig{
		Name:      "stderr-leak",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestHelperStdioStderrLeak$"},
		Env:       map[string]string{"VANDRA_MCPCLIENT_STDERR_HELPER": "1"},
	})
	if err == nil {
		t.Fatal("expected probe error from failing stdio server")
	}
	if strings.Contains(err.Error(), "top-secret-value") || strings.Contains(err.Error(), "SECRET_TOKEN") {
		t.Fatalf("probe error leaked stderr: %v", err)
	}
}

func TestStdioBoundsInFlightRequests(t *testing.T) {
	was := maxInFlightRequests
	maxInFlightRequests = 2
	t.Cleanup(func() { maxInFlightRequests = was })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cl, err := Connect(ctx, ServerConfig{
		Name:      "bound",
		Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestHelperStdioStall$"},
		Env:       map[string]string{"VANDRA_MCPCLIENT_STALL_HELPER": "1"},
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = cl.Close() }()

	callCtx, callCancel := context.WithCancel(ctx)
	defer callCancel()
	started := make(chan struct{}, 2)
	for range 2 {
		go func() {
			started <- struct{}{}
			_, _ = cl.CallToolRaw(callCtx, "slow", json.RawMessage(`{}`))
		}()
	}
	<-started
	<-started
	// Wait briefly until both requests have registered in the waiting map.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, err = cl.CallToolRaw(ctx, "overflow", json.RawMessage(`{}`))
		if errors.Is(err, ErrTooManyRequests) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected ErrTooManyRequests when in-flight limit reached, got %v", err)
}
