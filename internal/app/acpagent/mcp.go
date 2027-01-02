package acpagent

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"golang.org/x/net/netutil"
)

const maxMCPCalls = 16

// mcpServerName is the name agents know the Node's tools by.
const mcpServerName = "vandra"

// errMCPDetached says the plugin is detaching for a Node restart; BridgeMCP
// retries the request once the next plugin re-binds the endpoint.
var errMCPDetached = errors.New("acpagent: MCP endpoint detaching")

// mcpWait bounds a tool call waiting for Reattach to claim a held turn;
// mcpCallTimeout bounds one tool call once started; variables for tests.
var (
	mcpWait        = 2 * time.Minute
	mcpCallTimeout = 5 * time.Minute
)

// Each endpoint belongs to one opened session, including while it is idle.
// The bearer is passed in the child's environment, never its command line.
type mcpServer struct {
	mu                   sync.Mutex
	listener             net.Listener
	server               *http.Server
	socket               string
	name, token, address string
	tools                []app.Tool
	turn                 *mcpTurn
	expecting            bool
	detached             bool
	turnReady            chan struct{}
	slots                chan struct{}
	revision             uint64
	changed              chan struct{}
}

type mcpTurn struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	out    app.Output
	calls  sync.WaitGroup
}

func newMCP(tools []app.Tool) (*mcpServer, error) {
	return newMCPAt("", "", "", tools)
}

func newMCPAt(socket, token, name string, tools []app.Tool) (*mcpServer, error) {
	listener, address, err := listenMCP(socket)
	if err != nil {
		return nil, err
	}
	if token == "" {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			_ = listener.Close()
			return nil, err
		}
		token = hex.EncodeToString(secret)
	}
	if name == "" {
		id := make([]byte, 6)
		if _, err := rand.Read(id); err != nil {
			_ = listener.Close()
			return nil, err
		}
		name = mcpServerName + "_" + hex.EncodeToString(id)
	}
	m := &mcpServer{
		listener:  listener,
		socket:    socket,
		name:      name,
		token:     token,
		address:   address,
		tools:     tools,
		turnReady: make(chan struct{}),
		slots:     make(chan struct{}, maxMCPCalls),
		changed:   make(chan struct{}),
	}
	m.server = &http.Server{Handler: m, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: mcpWait + mcpCallTimeout + time.Minute, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	go func() { _ = m.server.Serve(netutil.LimitListener(listener, maxMCPCalls+2)) }()
	return m, nil
}

func (m *mcpServer) wakeTurnLocked() {
	close(m.turnReady)
	m.turnReady = make(chan struct{})
}

func (m *mcpServer) expectTurn() {
	m.mu.Lock()
	m.expecting = true
	m.mu.Unlock()
}

func (m *mcpServer) clearExpecting() {
	m.mu.Lock()
	if m.expecting {
		m.expecting = false
		m.wakeTurnLocked()
	}
	m.mu.Unlock()
}

func (m *mcpServer) config() (acp.McpServer, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(map[string]any{"name": m.name, "command": exe, "args": []string{"acp-mcp"}, "env": []any{
		map[string]string{"name": "VANDRA_ACP_MCP_ADDRESS", "value": m.address},
		map[string]string{"name": "VANDRA_ACP_MCP_TOKEN", "value": m.token},
	}})
	return b, err
}

func (m *mcpServer) serve(ctx context.Context, tools []app.Tool, out app.Output) func() {
	turnCtx, cancel := context.WithCancelCause(ctx)
	t := &mcpTurn{ctx: turnCtx, cancel: cancel, out: out}
	m.mu.Lock()
	m.tools, m.turn, m.expecting = tools, t, false
	m.wakeTurnLocked()
	m.notifyLocked()
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		m.turn = nil
		if errors.Is(context.Cause(ctx), app.ErrDetached) {
			m.detached = true
			cancel(app.ErrDetached)
		} else {
			m.tools = nil
			m.notifyLocked()
			cancel(context.Canceled)
		}
		m.wakeTurnLocked()
		m.mu.Unlock()
		t.calls.Wait()
	}
}

// detach closes the HTTP listener without unlinking a Unix socket, so a slow
// exit cannot remove a socket the next plugin has already bound.
func (m *mcpServer) detach() {
	m.mu.Lock()
	m.detached = true
	m.expecting = false
	if m.turn != nil {
		m.turn.cancel(app.ErrDetached)
	}
	m.wakeTurnLocked()
	m.notifyLocked()
	m.mu.Unlock()
	detachMCPListener(m.listener)
	_ = m.server.Close()
}

func (m *mcpServer) close() {
	m.mu.Lock()
	m.expecting = false
	detached := m.detached
	if m.turn != nil {
		m.turn.cancel(context.Canceled)
	}
	m.wakeTurnLocked()
	m.notifyLocked()
	m.mu.Unlock()
	_ = m.server.Close()
	if m.socket != "" && !detached {
		_ = os.Remove(m.socket)
	}
}

func (m *mcpServer) isDetached() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.detached
}

func (m *mcpServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+m.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if m.isDetached() {
		http.Error(w, "restarting", http.StatusServiceUnavailable)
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
	if errors.Is(err, errMCPDetached) {
		http.Error(w, "restarting", http.StatusServiceUnavailable)
		return
	}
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
