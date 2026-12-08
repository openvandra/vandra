package acpagent

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/acp"
	"golang.org/x/net/netutil"
)

const maxMCPCalls = 16

// mcpServerName is the name agents know the Node's tools by.
const mcpServerName = "vandra"

// Each endpoint belongs to one opened session, including while it is idle.
// The bearer is passed in the child's environment, never its command line.
type mcpServer struct {
	mu             sync.Mutex
	server         *http.Server
	token, address string
	tools          []app.Tool
	turn           *mcpTurn
	slots          chan struct{}
	revision       uint64
	changed        chan struct{}
}

type mcpTurn struct {
	ctx    context.Context
	cancel context.CancelFunc
	out    app.Output
	calls  sync.WaitGroup
}

func newMCP(tools []app.Tool) (*mcpServer, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		_ = listener.Close()
		return nil, err
	}
	m := &mcpServer{token: hex.EncodeToString(secret), address: "http://" + listener.Addr().String(), tools: tools, slots: make(chan struct{}, maxMCPCalls), changed: make(chan struct{})}
	m.server = &http.Server{Handler: m, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 5 * time.Minute, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	go func() { _ = m.server.Serve(netutil.LimitListener(listener, maxMCPCalls)) }()
	return m, nil
}

func (m *mcpServer) config() (acp.McpServer, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(map[string]any{"name": mcpServerName, "command": exe, "args": []string{"acp-mcp"}, "env": []any{
		map[string]string{"name": "VANDRA_ACP_MCP_ADDRESS", "value": m.address},
		map[string]string{"name": "VANDRA_ACP_MCP_TOKEN", "value": m.token},
	}})
	return b, err
}

func (m *mcpServer) serve(ctx context.Context, tools []app.Tool, out app.Output) func() {
	ctx, cancel := context.WithCancel(ctx)
	t := &mcpTurn{ctx: ctx, cancel: cancel, out: out}
	m.mu.Lock()
	m.tools, m.turn = tools, t
	m.notifyLocked()
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		m.turn, m.tools = nil, nil
		m.notifyLocked()
		cancel()
		m.mu.Unlock()
		t.calls.Wait()
	}
}

func (m *mcpServer) close() {
	m.mu.Lock()
	if m.turn != nil {
		m.turn.cancel()
	}
	m.mu.Unlock()
	_ = m.server.Close()
}

func (m *mcpServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+m.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/changes" {
		m.changes(w, r)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	default:
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	var req mcpRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, acp.MaxMessage)).Decode(&req) != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	result, err := m.request(r.Context(), req)
	reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if err != nil {
		reply["error"] = map[string]any{"code": -32602, "message": err.Error()}
	} else {
		reply["result"] = result
	}
	b, err := json.Marshal(reply)
	if err != nil || len(b) > acp.MaxMessage {
		http.Error(w, "response too large", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}
