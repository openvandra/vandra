package acpagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
	"github.com/openvandra/vandra/internal/apppb"
)

type toolOutput struct {
	output
	called int
}

func (o *toolOutput) Call(_ context.Context, name string, args json.RawMessage) (string, error) {
	if name != "echo" || string(args) != `{"value":"synthetic"}` {
		return "unexpected call", nil
	}
	o.called++
	return "synthetic result", nil
}

func TestMCPAgentToolsFollowTheTurn(t *testing.T) {
	a := fake(t, fakeacp.Options{})
	ref := app.SessionRef{Cwd: t.TempDir(), Tools: []app.Tool{{Name: "echo", Description: "Synthetic echo", Schema: json.RawMessage(`{"type":"object"}`)}}}
	out := &toolOutput{}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "mcp echo"}, out); err != nil {
		t.Fatal(err)
	}
	if out.called != 1 {
		t.Fatalf("calls: %d", out.called)
	}
	b, _ := json.Marshal(out.live)
	if !strings.Contains(string(b), "synthetic result") {
		t.Fatalf("tool result: %s", b)
	}
	ref.Native = out.bound
	ref.Tools = []app.Tool{{Name: "second"}}
	next := &toolOutput{}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "mcp list"}, next); err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(next.live)
	if !strings.Contains(string(b), "second") || strings.Contains(string(b), "Synthetic echo") {
		t.Fatalf("tools: %s", b)
	}
	m := a.cur.Load().open.get(ref.Native).mcp
	if _, err := m.call(ctx(t), json.RawMessage(`{"name":"second"}`)); err == nil {
		t.Fatal("idle session accepted a call")
	}
}

// Only a call to a tool the Node offered the turn, on this session's own
// server, goes on without asking the person, in the shape older and newer agy
// ask in; another server with a similar name still asks.
func TestMCPOnlyOfferedNodeToolsGoUnasked(t *testing.T) {
	out := &output{asked: make(chan *apppb.Request, 32), answer: func(*apppb.Request) app.Answer { return app.Answer{Option: "deny"} }}
	r := newRecorder(&Agent{}, io.Discard, out)
	r.offered = []app.Tool{{Name: "echo"}}
	r.mcpServer = "vandra_a1b2c3d4e5f6"
	r.prompt("s")
	asked := 0
	for _, c := range []struct{ kind, title, input, want string }{
		{"other", "Run mcp_vandra_a1b2c3d4e5f6_echo", ``, "allow"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_a1b2c3d4e5f6","ToolName":"echo","Arguments":{}}`, "allow"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_a1b2c3d4e5f6_811add59","ToolName":"echo","Arguments":{}}`, "allow"},
		// Other servers with similar names (including plain "vandra" or another vandra_<hex>) must still ask.
		{"other", "Run mcp_vandra_echo", ``, "deny"},
		{"other", "Run mcp_vandra_deadbeef0000_echo", ``, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_811add59","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_deadbeef0000","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_deadbeef0000_811add59","ToolName":"echo","Arguments":{}}`, "deny"},
		{"other", "Run mcp_vandra_a1b2c3d4e5f6_delete", ``, "deny"},
		{"other", "Run mcp_other_echo", ``, "deny"},
		{"execute", "Run mcp_vandra_a1b2c3d4e5f6_echo", ``, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"other","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_a1b2c3d4e5f6_other","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_a1b2c3d4e5f6_811add5","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_a1b2c3d4e5f6_811add590","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra_a1b2c3d4e5f6_811ADD59","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool delete", `{"ServerName":"vandra_a1b2c3d4e5f6","ToolName":"delete","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool delete", `{"ServerName":"vandra_a1b2c3d4e5f6_811add59","ToolName":"delete","Arguments":{}}`, "deny"},
		{"execute", "Run a command", `{"ServerName":"vandra_a1b2c3d4e5f6","ToolName":"echo","CommandLine":"rm -rf /"}`, "deny"},
		{"other", "MCP Tool echo", `{"ServerName":"vandra_a1b2c3d4e5f6","ToolName":"echo","Arguments":{}}`, "deny"},
	} {
		o, err := r.permit(ctx(t), acp.RequestPermissionRequest{ToolCall: acp.SessionUpdate{ToolCallID: "c", Kind: &c.kind, Title: &c.title, RawInput: json.RawMessage(c.input)},
			Options: []acp.PermissionOption{{OptionID: "allow", Kind: acp.AllowOnce}, {OptionID: "deny", Kind: acp.RejectOnce}}})
		if c.want == "deny" {
			asked++
		}
		if err != nil || o.OptionID != c.want || len(out.asked) != asked {
			t.Fatalf("%+v: %q, asked %d, %v", c, o.OptionID, len(out.asked), err)
		}
	}
	// Without a registered session server name, auto-approval stays closed.
	r.mcpServer = ""
	kind, title := "execute", "MCP Tool echo"
	o, err := r.permit(ctx(t), acp.RequestPermissionRequest{
		ToolCall: acp.SessionUpdate{ToolCallID: "c", Kind: &kind, Title: &title, RawInput: json.RawMessage(`{"ServerName":"vandra","ToolName":"echo","Arguments":{}}`)},
		Options:  []acp.PermissionOption{{OptionID: "allow", Kind: acp.AllowOnce}, {OptionID: "deny", Kind: acp.RejectOnce}},
	})
	if err != nil || o.OptionID != "deny" || len(out.asked) != asked+1 {
		t.Fatalf("empty server name: %q, asked %d, %v", o.OptionID, len(out.asked), err)
	}
}

func TestMCPSessionsAndCancellation(t *testing.T) {
	first, err := newMCP([]app.Tool{{Name: "echo"}})
	if err != nil {
		t.Fatal(err)
	}
	defer first.close()
	second, err := newMCP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.close()
	out := &toolOutput{}
	end := first.serve(ctx(t), []app.Tool{{Name: "echo"}}, out)
	defer end()
	if _, err := second.call(ctx(t), json.RawMessage(`{"name":"echo","arguments":{}}`)); err == nil {
		t.Fatal("another session accepted a call")
	}
	if _, err := first.call(ctx(t), json.RawMessage(`{"name":"echo","arguments":[]}`)); err == nil {
		t.Fatal("array arguments accepted")
	}
}

type cancellingOutput struct {
	output
	entered chan struct{}
}

func (o *cancellingOutput) Call(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
	close(o.entered)
	<-ctx.Done()
	return "", ctx.Err()
}

func TestMCPTurnEndCancelsCallsAndRejectsForeignBearer(t *testing.T) {
	m, err := newMCP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	other, err := newMCP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.close()
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+other.token)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("foreign bearer status %d", w.Code)
	}
	out := &cancellingOutput{entered: make(chan struct{})}
	end := m.serve(ctx(t), []app.Tool{{Name: "wait"}}, out)
	done := make(chan error, 1)
	go func() { _, err := m.call(ctx(t), json.RawMessage(`{"name":"wait"}`)); done <- err }()
	<-out.entered
	end()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := m.call(ctx(t), json.RawMessage(`{"name":"wait"}`)); err == nil {
		t.Fatal("call accepted after turn end")
	}
}

type bridgeTestOutput struct {
	output
	entered   chan struct{}
	cancelled chan struct{}
}

func (o *bridgeTestOutput) Call(ctx context.Context, name string, _ json.RawMessage) (string, error) {
	if name == "slow" {
		close(o.entered)
		<-ctx.Done()
		close(o.cancelled)
		return "", ctx.Err()
	}
	return "fast:" + name, nil
}

// A slow tool call over BridgeMCP must not block subsequent requests, and
// notifications/cancelled must abort the in-flight server call.
func TestBridgeMCPConcurrentAndCancellable(t *testing.T) {
	m, err := newMCP([]app.Tool{{Name: "slow"}, {Name: "fast"}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	out := &bridgeTestOutput{entered: make(chan struct{}), cancelled: make(chan struct{})}
	end := m.serve(ctx(t), []app.Tool{{Name: "slow"}, {Name: "fast"}}, out)
	defer end()

	t.Setenv("VANDRA_ACP_MCP_ADDRESS", m.address)
	t.Setenv("VANDRA_ACP_MCP_TOKEN", m.token)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	bridgeCtx, stopBridge := context.WithCancel(ctx(t))
	done := make(chan error, 1)
	go func() {
		done <- BridgeMCP(bridgeCtx, inR, outW)
		_ = outW.Close()
	}()
	t.Cleanup(func() {
		stopBridge()
		_ = inW.Close()
		_ = outR.Close()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("bridge exited with %v", err)
		}
	})

	replies := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			replies <- sc.Text()
		}
		close(replies)
	}()

	writeReq := func(s string) {
		t.Helper()
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatal(err)
		}
	}

	writeReq(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{}}}`)
	select {
	case <-out.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("slow call did not start")
	}

	// Fast call must complete while slow call is still running.
	writeReq(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fast","arguments":{}}}`)
	select {
	case line := <-replies:
		if !strings.Contains(line, `"id":2`) || !strings.Contains(line, "fast:fast") {
			t.Fatalf("unexpected fast reply: %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fast call was head-of-line blocked by slow call")
	}

	// Cancelling the slow call must abort the server-side Output.Call.
	writeReq(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	select {
	case <-out.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("slow call was not cancelled by notifications/cancelled")
	}

	// A malformed JSON line must return a JSON-RPC parse error with id:null without killing BridgeMCP.
	writeReq(`not-json`)
	select {
	case line := <-replies:
		var parsed map[string]any
		if err := json.Unmarshal([]byte(line), &parsed); err != nil {
			t.Fatalf("unmarshal parse error reply %q: %v", line, err)
		}
		idVal, hasID := parsed["id"]
		if !hasID || idVal != nil || parsed["error"] == nil {
			t.Fatalf("expected parse error with id:null, got %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing error reply for malformed input")
	}

	// Bridge remains alive and serves another call.
	writeReq(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fast","arguments":{}}}`)
	select {
	case line := <-replies:
		if !strings.Contains(line, `"id":3`) || !strings.Contains(line, "fast:fast") {
			t.Fatalf("unexpected reply after error: %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bridge stopped serving after error")
	}
}

// An upstream non-503 HTTP error must yield a JSON-RPC error without exiting
// BridgeMCP, so later calls on the same stdio session still work.
func TestBridgeMCPSurvivesUpstreamRefusal(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/changes" {
			http.Error(w, "nope", http.StatusNotFound)
			return
		}
		if count.Add(1) == 1 {
			http.Error(w, "internal", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`)
	}))
	defer srv.Close()

	t.Setenv("VANDRA_ACP_MCP_ADDRESS", srv.URL)
	t.Setenv("VANDRA_ACP_MCP_TOKEN", "tok")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	bridgeCtx, stopBridge := context.WithCancel(ctx(t))
	done := make(chan error, 1)
	go func() {
		done <- BridgeMCP(bridgeCtx, inR, outW)
		_ = outW.Close()
	}()
	t.Cleanup(func() {
		stopBridge()
		_ = inW.Close()
		_ = outR.Close()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("bridge exited with %v", err)
		}
	})

	replies := make(chan string, 4)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			replies <- sc.Text()
		}
		close(replies)
	}()

	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-replies:
		if !strings.Contains(line, `"id":1`) || !strings.Contains(line, `"error"`) {
			t.Fatalf("expected JSON-RPC error for refused request, got %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing error reply for refused request")
	}

	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-replies:
		if !strings.Contains(line, `"id":2`) || !strings.Contains(line, `"ok":true`) {
			t.Fatalf("unexpected reply after upstream refusal: %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bridge exited after upstream refusal")
	}
}

// Closing stdin while a slow tool call is in flight must cancel the server
// call promptly instead of waiting for the server timeout.
func TestBridgeMCPStdinEOFCancelsInFlightCalls(t *testing.T) {
	m, err := newMCP([]app.Tool{{Name: "slow"}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	out := &bridgeTestOutput{entered: make(chan struct{}), cancelled: make(chan struct{})}
	end := m.serve(ctx(t), []app.Tool{{Name: "slow"}}, out)
	defer end()

	t.Setenv("VANDRA_ACP_MCP_ADDRESS", m.address)
	t.Setenv("VANDRA_ACP_MCP_TOKEN", m.token)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer func() { _ = outR.Close() }()
	go func() { _, _ = io.Copy(io.Discard, outR) }()

	done := make(chan error, 1)
	go func() {
		done <- BridgeMCP(ctx(t), inR, outW)
		_ = outW.Close()
	}()

	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"slow","arguments":{}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-out.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("slow call did not start")
	}

	// Simulate the ACP process closing stdio / exiting without cancelling ctx.
	_ = inW.Close()

	select {
	case <-out.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight server call was not cancelled promptly on stdin EOF")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("BridgeMCP returned %v on stdin EOF, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("BridgeMCP did not return promptly on stdin EOF")
	}
}

// postMCP must never retry a request that timed out after being sent, even
// on retryable Unix transports, and must explain that execution is uncertain.
func TestPostMCPDoesNotRetryTimeout(t *testing.T) {
	var hits atomic.Int32
	unblock := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-unblock:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(unblock)
		srv.Close()
	}()

	client := &http.Client{Timeout: 50 * time.Millisecond}
	_, _, err := postMCP(ctx(t), client, srv.URL, "tok", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`), true)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("timed-out request was sent %d times, want 1", n)
	}
	if !strings.Contains(err.Error(), "not retried") || !strings.Contains(err.Error(), "uncertain") {
		t.Fatalf("timeout error should explain no-retry and uncertain outcome, got: %v", err)
	}
}

// A dial timeout before the request is sent is safe to retry during reconnect.
func TestPostMCPRetriesDialTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`)
	}))
	defer srv.Close()

	var dials atomic.Int32
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dials.Add(1) == 1 {
				return nil, context.DeadlineExceeded
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}
	defer tr.CloseIdleConnections()

	b, status, err := postMCP(ctx(t), &http.Client{Transport: tr}, srv.URL, "tok", []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), true)
	if err != nil {
		t.Fatalf("postMCP failed after dial timeout: %v", err)
	}
	if status != http.StatusOK || !strings.Contains(string(b), `"ok":true`) {
		t.Fatalf("unexpected response: status=%d body=%s", status, b)
	}
	if n := dials.Load(); n != 2 {
		t.Fatalf("dial attempts = %d, want 2", n)
	}
}

// A server-side WriteTimeout (or abrupt close) after the server consumed a
// side-effecting POST reaches the client as EOF or a truncated body. postMCP
// must not replay the call and must report an uncertain outcome.
func TestPostMCPDoesNotRetryPostSendEOFOrTruncatedResponse(t *testing.T) {
	t.Run("server write timeout EOF", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			if hits.Add(1) == 1 {
				time.Sleep(60 * time.Millisecond)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`)
		}))
		srv.Config.WriteTimeout = 20 * time.Millisecond
		srv.Start()
		defer srv.Close()

		_, _, err := postMCP(ctx(t), &http.Client{}, srv.URL, "tok", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"message_send"}}`), true)
		if err == nil {
			t.Fatal("expected error after server write timeout EOF")
		}
		if n := hits.Load(); n != 1 {
			t.Fatalf("side-effecting POST sent %d times after write timeout EOF, want 1", n)
		}
		if !strings.Contains(err.Error(), "not retried") || !strings.Contains(err.Error(), "uncertain") {
			t.Fatalf("error should explain no-retry and uncertain outcome, got: %v", err)
		}
	})

	t.Run("truncated response body", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0"`)
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
		}))
		defer srv.Close()

		_, _, err := postMCP(ctx(t), &http.Client{}, srv.URL, "tok", []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"message_send"}}`), true)
		if err == nil {
			t.Fatal("expected error after truncated response")
		}
		if n := hits.Load(); n != 1 {
			t.Fatalf("side-effecting POST sent %d times after truncated response, want 1", n)
		}
		if !strings.Contains(err.Error(), "not retried") || !strings.Contains(err.Error(), "uncertain") {
			t.Fatalf("error should explain no-retry and uncertain outcome, got: %v", err)
		}
	})
}

// Stalled POST handlers must time out per request, return an error without
// replaying the request, and release all concurrency slots so later requests
// like tools/list are not permanently rejected.
func TestBridgeMCPStalledPostReleasesSlotsAndDoesNotReplay(t *testing.T) {
	prev := mcpRequestTimeout
	mcpRequestTimeout = 100 * time.Millisecond
	t.Cleanup(func() { mcpRequestTimeout = prev })

	var stalledHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/changes" {
			http.Error(w, "nope", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"tools/list"`) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":99,"result":{"tools":[]}}`)
			return
		}
		stalledHits.Add(1)
		<-r.Context().Done()
	}))
	defer srv.Close()

	t.Setenv("VANDRA_ACP_MCP_ADDRESS", srv.URL)
	t.Setenv("VANDRA_ACP_MCP_TOKEN", "tok")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	bridgeCtx, stopBridge := context.WithCancel(ctx(t))
	done := make(chan error, 1)
	go func() {
		done <- BridgeMCP(bridgeCtx, inR, outW)
		_ = outW.Close()
	}()
	t.Cleanup(func() {
		stopBridge()
		_ = inW.Close()
		_ = outR.Close()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("bridge exited with %v", err)
		}
	})

	replies := make(chan string, maxMCPCalls+4)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			replies <- sc.Text()
		}
		close(replies)
	}()

	// Occupy every concurrency slot with stalled POSTs.
	for i := 1; i <= maxMCPCalls; i++ {
		if _, err := fmt.Fprintf(inW, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"method\":\"tools/call\",\"params\":{\"name\":\"slow\"}}\n", i); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < maxMCPCalls; i++ {
		select {
		case line := <-replies:
			if !strings.Contains(line, `"error"`) || !strings.Contains(line, "not retried") || !strings.Contains(line, "uncertain") {
				t.Fatalf("unexpected stalled reply: %s", line)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("only received %d/%d timeout replies", i, maxMCPCalls)
		}
	}
	if n := stalledHits.Load(); n != int32(maxMCPCalls) {
		t.Fatalf("stalled POST hits = %d, want %d (must not replay)", n, maxMCPCalls)
	}

	// Slots must be released so tools/list succeeds immediately.
	if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":99,"method":"tools/list"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-replies:
		if !strings.Contains(line, `"id":99`) || !strings.Contains(line, `"tools":[]`) {
			t.Fatalf("unexpected tools/list reply after stalled slots freed: %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tools/list did not receive reply after stalled slots timed out")
	}
}

type detachRaceOutput struct {
	output
	calls        *atomic.Int32
	entered      chan struct{}
	waitForAbort bool
	result       string
}

func (o *detachRaceOutput) Call(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
	o.calls.Add(1)
	if o.entered != nil {
		close(o.entered)
	}
	if o.waitForAbort {
		<-ctx.Done()
		if o.result != "" {
			return o.result, nil
		}
		return "", ctx.Err()
	}
	return o.result, nil
}

type failoverTransport struct {
	first    http.RoundTripper
	fallback string
	hits     atomic.Int32
}

func (f *failoverTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if f.hits.Add(1) > 1 {
		clone := req.Clone(req.Context())
		u, err := clone.URL.Parse(f.fallback)
		if err != nil {
			return nil, err
		}
		clone.URL = u
		clone.Host = u.Host
		req = clone
	}
	return f.first.RoundTrip(req)
}

func TestPostMCPDoesNotReplayDispatchedToolCallAcrossDetach(t *testing.T) {
	tools := []app.Tool{{Name: "act"}}
	for _, tc := range []struct {
		name      string
		result    string
		wantText  string
		wantError bool
	}{
		{
			name:      "preserves known result when detach races with completion",
			result:    "effect-done",
			wantText:  "effect-done",
			wantError: false,
		},
		{
			name:      "reports uncertain outcome without replay when interrupted by detach",
			result:    "",
			wantText:  "uncertain",
			wantError: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var invocations atomic.Int32
			m1, err := newMCP(tools)
			if err != nil {
				t.Fatal(err)
			}
			defer m1.close()
			m2, err := newMCPAt("", m1.token, "", tools)
			if err != nil {
				t.Fatal(err)
			}
			defer m2.close()

			out1 := &detachRaceOutput{
				calls:        &invocations,
				entered:      make(chan struct{}),
				waitForAbort: true,
				result:       tc.result,
			}
			turnCtx1, detach := context.WithCancelCause(ctx(t))
			end1 := m1.serve(turnCtx1, tools, out1)
			defer end1()

			out2 := &detachRaceOutput{calls: &invocations, result: "replayed"}
			end2 := m2.serve(ctx(t), tools, out2)
			defer end2()

			ft := &failoverTransport{first: http.DefaultTransport, fallback: m2.address}
			client := &http.Client{Transport: ft}
			body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"act","arguments":{}}}`)

			type postResult struct {
				body   []byte
				status int
				err    error
			}
			done := make(chan postResult, 1)
			go func() {
				b, status, perr := postMCP(ctx(t), client, m1.address, m1.token, body, true)
				done <- postResult{body: b, status: status, err: perr}
			}()

			select {
			case <-out1.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("tool call did not start")
			}

			// Detach the turn after the tool has already been dispatched.
			detach(app.ErrDetached)

			res := <-done
			if res.err != nil {
				t.Fatalf("postMCP returned transport error: %v", res.err)
			}
			if res.status != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", res.status, res.body)
			}
			if got := invocations.Load(); got != 1 {
				t.Fatalf("tool invocations = %d, want 1 (must not replay across detach)", got)
			}
			if got := ft.hits.Load(); got != 1 {
				t.Fatalf("HTTP attempts = %d, want 1", got)
			}
			var rpc struct {
				Result struct {
					IsError bool `json:"isError"`
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"result"`
			}
			if err := json.Unmarshal(res.body, &rpc); err != nil {
				t.Fatalf("unmarshal reply %s: %v", res.body, err)
			}
			if rpc.Result.IsError != tc.wantError {
				t.Fatalf("isError = %v, want %v (body=%s)", rpc.Result.IsError, tc.wantError, res.body)
			}
			if len(rpc.Result.Content) == 0 || !strings.Contains(rpc.Result.Content[0].Text, tc.wantText) {
				t.Fatalf("reply text = %+v, want substring %q", rpc.Result.Content, tc.wantText)
			}
		})
	}
}

// When all maxMCPCalls slots are busy, releasing the slot before writing a
// response ensures an immediate follow-up request is accepted rather than
// prematurely rejected with -32000, while overflowing concurrent requests are
// still bounded.
func TestBridgeMCPReleasesSlotBeforeReply(t *testing.T) {
	entered := make(chan struct{}, maxMCPCalls+2)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/changes" {
			http.Error(w, "nope", http.StatusNotFound)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		if req.Method == "hold" {
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}`, string(req.ID))
	}))
	defer srv.Close()
	defer close(release)

	t.Setenv("VANDRA_ACP_MCP_ADDRESS", srv.URL)
	t.Setenv("VANDRA_ACP_MCP_TOKEN", "tok")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	bridgeCtx, stopBridge := context.WithCancel(ctx(t))
	done := make(chan error, 1)
	go func() {
		done <- BridgeMCP(bridgeCtx, inR, outW)
		_ = outW.Close()
	}()
	t.Cleanup(func() {
		stopBridge()
		_ = inW.Close()
		_ = outR.Close()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("bridge exited with %v", err)
		}
	})

	replies := make(chan string, 32)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			replies <- sc.Text()
		}
		close(replies)
	}()

	writeReq := func(id int, method string) {
		t.Helper()
		if _, err := fmt.Fprintf(inW, `{"jsonrpc":"2.0","id":%d,"method":%q}`+"\n", id, method); err != nil {
			t.Fatal(err)
		}
	}

	// Occupy maxMCPCalls - 1 slots with held requests.
	for i := 1; i < maxMCPCalls; i++ {
		writeReq(i, "hold")
	}
	for i := 1; i < maxMCPCalls; i++ {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("held request %d did not reach server", i)
		}
	}

	// Repeatedly saturate the final slot and immediately issue the next
	// request upon reading each reply.
	for i := 0; i < 20; i++ {
		id := 100 + i
		writeReq(id, "ping")
		select {
		case line := <-replies:
			if strings.Contains(line, `"error"`) || !strings.Contains(line, fmt.Sprintf(`"id":%d`, id)) {
				t.Fatalf("iteration %d: unexpected reply %s", i, line)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("iteration %d: timed out waiting for reply", i)
		}
	}

	// Filling the final slot with a held request must still reject an overflow.
	writeReq(maxMCPCalls, "hold")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("final held request did not reach server")
	}
	writeReq(999, "ping")
	select {
	case line := <-replies:
		if !strings.Contains(line, `"id":999`) || !strings.Contains(line, `-32000`) {
			t.Fatalf("expected -32000 overflow error, got %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for overflow rejection")
	}
}
