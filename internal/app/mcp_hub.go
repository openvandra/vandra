package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/mcpclient"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	mcpHubServerName     = "vandra_hub"
	mcpHubMaxBody        = 4 << 20
	mcpHubMaxConcurrent  = 32
	mcpHubOnDemandOver   = 10
	mcpHubDefaultIdle    = 5 * time.Minute
	mcpHubDefaultCall    = 60 * time.Second
	mcpHubDefaultStartup = 15 * time.Second
	mcpHubReapEvery      = 30 * time.Second
	mcpHubMaxFindFull    = 5
	mcpHubMaxFindBrief   = 15
	mcpHubMaxQueryBytes  = 2048
	mcpHubMaxGrants      = 256
)

var errHubDisabled = errors.New("MCP Hub is disabled")

type hubGrant struct {
	token      string
	agentID    string
	cwd        string
	scopeKey   string
	secretFile string
}

type hubBackend struct {
	mu          sync.Mutex
	serverID    string
	configKey   string
	client      *mcpclient.Client
	tools       []mcpclient.Tool
	active      int
	lastUsed    time.Time
	idleTimeout time.Duration
	keepAlive   bool
}

func (b *hubBackend) closeClient() {
	b.mu.Lock()
	cl := b.client
	b.client = nil
	b.tools = nil
	b.mu.Unlock()
	if cl != nil {
		_ = cl.Close()
	}
}

func (b *hubBackend) invalidateClient(cl *mcpclient.Client) {
	if cl == nil {
		return
	}
	b.mu.Lock()
	matched := b.client == cl
	if matched {
		b.client = nil
		b.tools = nil
	}
	b.mu.Unlock()
	if matched {
		_ = cl.Close()
	}
}

// mcpHub serves a loopback-only Streamable HTTP MCP gateway for this Node,
// aggregating non-direct external MCP servers, reusing stdio backend
// processes, enforcing disabled_tools across all agents, and optionally
// exposing tools on demand via find_tools and call_tool.
type mcpHub struct {
	a *App

	mu            sync.Mutex
	started       bool
	closed        bool
	listener      net.Listener
	server        *http.Server
	addr          string
	secretDir     string
	tempDir       string
	grants        []*hubGrant
	grantsByScope map[string]*hubGrant
	backends      map[string]*hubBackend
	slots         chan struct{}
	stopReap      chan struct{}
}

func newMCPHub(a *App) *mcpHub {
	return &mcpHub{
		a:             a,
		grantsByScope: map[string]*hubGrant{},
		backends:      map[string]*hubBackend{},
		slots:         make(chan struct{}, mcpHubMaxConcurrent),
		stopReap:      make(chan struct{}),
	}
}

func (h *mcpHub) ensureStarted() (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return "", errors.New("mcp hub closed")
	}
	if h.started {
		return h.addr, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	dir := h.a.Secrets
	var tempDir string
	if dir == "" {
		tempDir, err = os.MkdirTemp("", "vandra-mcphub-*")
		if err != nil {
			_ = ln.Close()
			return "", err
		}
		dir = tempDir
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		_ = ln.Close()
		return "", err
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    8192,
	}
	h.started = true
	h.listener = ln
	h.server = srv
	h.addr = "http://" + ln.Addr().String()
	h.secretDir = dir
	h.tempDir = tempDir
	go func() { _ = srv.Serve(ln) }()
	go h.reapLoop()
	return h.addr, nil
}

// grantFor issues or reuses a scope-bound credential for (agentID, cwd).
func (h *mcpHub) grantFor(agentID, cwd string) (*hubGrant, error) {
	scopeKey := agentID + "\x00" + cwd
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errors.New("mcp hub closed")
	}
	if g := h.grantsByScope[scopeKey]; g != nil {
		return g, nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(raw)
	secPath := filepath.Join(h.secretDir, "mcphub-"+token[:16]+".json")
	payload, _ := json.Marshal(MCPSecrets{Headers: map[string]string{"Authorization": "Bearer " + token}})
	if err := os.WriteFile(secPath, payload, 0o600); err != nil {
		return nil, err
	}
	if len(h.grants) >= mcpHubMaxGrants {
		evicted := h.grants[0]
		h.grants = h.grants[1:]
		delete(h.grantsByScope, evicted.scopeKey)
		if evicted.secretFile != "" {
			_ = os.Remove(evicted.secretFile)
		}
	}
	g := &hubGrant{
		token:      token,
		agentID:    agentID,
		cwd:        cwd,
		scopeKey:   scopeKey,
		secretFile: secPath,
	}
	h.grants = append(h.grants, g)
	h.grantsByScope[scopeKey] = g
	return g, nil
}

func (h *mcpHub) authenticate(authHeader string) *hubGrant {
	h.mu.Lock()
	defer h.mu.Unlock()
	var matched *hubGrant
	got := []byte(authHeader)
	for _, g := range h.grants {
		if subtle.ConstantTimeCompare(got, []byte("Bearer "+g.token)) == 1 {
			matched = g
		}
	}
	return matched
}

func (h *mcpHub) reapLoop() {
	tick := time.NewTicker(mcpHubReapEvery)
	defer tick.Stop()
	for {
		select {
		case <-h.stopReap:
			return
		case <-tick.C:
			h.reapIdle()
		}
	}
}

func (h *mcpHub) reapIdle() {
	now := time.Now()
	h.mu.Lock()
	var list []*hubBackend
	for _, b := range h.backends {
		list = append(list, b)
	}
	h.mu.Unlock()
	for _, b := range list {
		b.mu.Lock()
		idle := b.client != nil && b.active == 0 && !b.keepAlive && now.Sub(b.lastUsed) >= b.idleTimeout
		cl := b.client
		if idle {
			b.client = nil
			b.tools = nil
		}
		b.mu.Unlock()
		if idle && cl != nil {
			_ = cl.Close()
		}
	}
}

func (h *mcpHub) invalidateServer(id string) {
	h.mu.Lock()
	b := h.backends[id]
	delete(h.backends, id)
	h.mu.Unlock()
	if b != nil {
		b.closeClient()
	}
}

func (h *mcpHub) stopBackends() {
	h.mu.Lock()
	all := h.backends
	h.backends = map[string]*hubBackend{}
	h.mu.Unlock()
	for _, b := range all {
		b.closeClient()
	}
}

func (h *mcpHub) close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	srv := h.server
	grants := h.grants
	h.grants = nil
	h.grantsByScope = map[string]*hubGrant{}
	tempDir := h.tempDir
	all := h.backends
	h.backends = map[string]*hubBackend{}
	close(h.stopReap)
	h.mu.Unlock()
	for _, b := range all {
		b.closeClient()
	}
	if srv != nil {
		_ = srv.Close()
	}
	for _, g := range grants {
		if g.secretFile != "" {
			_ = os.Remove(g.secretFile)
		}
	}
	if tempDir != "" {
		_ = os.RemoveAll(tempDir)
	}
}

// entry builds the single local Streamable HTTP MCPServer representing all
// routed servers for (agentID, cwd), bound to a scope-specific credential.
func (h *mcpHub) entry(agentID, cwd string, routed []*apppb.McpServer, onDemand bool) (MCPServer, bool) {
	addr, err := h.ensureStarted()
	if err != nil {
		slog.Warn("starting local MCP hub failed; falling back to direct servers", "err", err)
		return MCPServer{}, false
	}
	grant, err := h.grantFor(agentID, cwd)
	if err != nil {
		slog.Warn("issuing local MCP hub credential failed; falling back to direct servers", "err", err)
		return MCPServer{}, false
	}
	q := url.Values{}
	q.Set("agent", agentID)
	if cwd != "" {
		q.Set("cwd", cwd)
	}
	digest := sha256.New()
	digest.Write([]byte(grant.token[:16]))
	digest.Write([]byte{0})
	if onDemand {
		digest.Write([]byte("on-demand\x00"))
	}
	for _, s := range routed {
		digest.Write([]byte(s.GetId()))
		digest.Write([]byte{0})
		digest.Write([]byte(s.GetSecretVersion()))
		digest.Write([]byte{0})
		for _, dt := range s.GetDisabledTools() {
			digest.Write([]byte(dt))
			digest.Write([]byte{1})
		}
		digest.Write([]byte{2})
	}
	return MCPServer{
		ID:            mcpHubServerName,
		Name:          mcpHubServerName,
		Transport:     apppb.McpTransport_MCP_TRANSPORT_HTTP,
		URL:           addr + "/mcp?" + q.Encode(),
		SecretFile:    grant.secretFile,
		SecretVersion: hex.EncodeToString(digest.Sum(nil)[:16]),
	}, true
}

func (h *mcpHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	grant := h.authenticate(r.Header.Get("Authorization"))
	if grant == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/mcp" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if (q.Has("agent") && q.Get("agent") != grant.agentID) || (q.Has("cwd") && q.Get("cwd") != grant.cwd) {
		http.Error(w, "forbidden: credential does not match requested scope", http.StatusForbidden)
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		http.Error(w, "busy", http.StatusTooManyRequests)
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id,omitempty"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params,omitempty"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, mcpHubMaxBody)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	result, rpcErr := h.handleRPC(r.Context(), grant.agentID, grant.cwd, req.Method, req.Params)
	reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if rpcErr != nil {
		reply["error"] = rpcErr
	} else {
		reply["result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

type hubRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (h *mcpHub) routeState(ctx context.Context, agentID, cwd string) ([]*apppb.McpServer, bool, error) {
	var (
		routed   []*apppb.McpServer
		onDemand bool
	)
	err := h.a.srv.Update(ctx, func(tx state.Tx) error {
		settings, err := loadMCPSettings(tx)
		if err != nil {
			return err
		}
		if !settings.GetHubEnabled() {
			return errHubDisabled
		}
		onDemand = hubOnDemand(settings)
		for _, s := range h.a.resolvedMCPServers(tx, agentID, cwd) {
			if !s.GetDirect() {
				routed = append(routed, s)
			}
		}
		return nil
	})
	return routed, onDemand, err
}

func (h *mcpHub) backendConfigKey(s *apppb.McpServer) string {
	d := sha256.New()
	d.Write([]byte(s.GetTransport().String()))
	d.Write([]byte{0})
	d.Write([]byte(s.GetCommand()))
	d.Write([]byte{0})
	for _, a := range s.GetArgs() {
		d.Write([]byte(a))
		d.Write([]byte{1})
	}
	d.Write([]byte{0})
	d.Write([]byte(s.GetUrl()))
	d.Write([]byte{0})
	d.Write([]byte(s.GetSecretVersion()))
	return hex.EncodeToString(d.Sum(nil)[:16])
}

func (h *mcpHub) getBackend(s *apppb.McpServer) *hubBackend {
	key := h.backendConfigKey(s)
	idle := mcpHubDefaultIdle
	if s.GetIdleTimeoutSec() > 0 {
		idle = time.Duration(s.GetIdleTimeoutSec()) * time.Second
	}
	h.mu.Lock()
	b := h.backends[s.GetId()]
	if b == nil || b.configKey != key {
		old := b
		b = &hubBackend{
			serverID:    s.GetId(),
			configKey:   key,
			idleTimeout: idle,
			keepAlive:   s.GetKeepAlive(),
		}
		h.backends[s.GetId()] = b
		h.mu.Unlock()
		if old != nil {
			old.closeClient()
		}
		return b
	}
	b.mu.Lock()
	b.idleTimeout = idle
	b.keepAlive = s.GetKeepAlive()
	b.mu.Unlock()
	h.mu.Unlock()
	return b
}

func (h *mcpHub) connectBackend(ctx context.Context, s *apppb.McpServer, b *hubBackend) (*mcpclient.Client, []mcpclient.Tool, func(), error) {
	makeRelease := func() func() {
		var once sync.Once
		return func() {
			once.Do(func() {
				b.mu.Lock()
				if b.active > 0 {
					b.active--
				}
				b.lastUsed = time.Now()
				b.mu.Unlock()
			})
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.client != nil {
		if !b.client.Closed() {
			b.active++
			b.lastUsed = time.Now()
			return b.client, b.tools, makeRelease(), nil
		}
		stale := b.client
		b.client = nil
		b.tools = nil
		_ = stale.Close()
	}
	var sec MCPSecrets
	if s.GetSecretVersion() != "" {
		var err error
		if sec, err = ReadMCPSecrets(h.a.mcpSecretFile(s)); err != nil {
			return nil, nil, nil, err
		}
	}
	startup := mcpHubDefaultStartup
	if s.GetStartupTimeoutSec() > 0 {
		startup = time.Duration(s.GetStartupTimeoutSec()) * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, startup)
	defer cancel()
	cl, err := mcpclient.Connect(cctx, mcpclient.ServerConfig{
		Name:      s.GetName(),
		Transport: s.GetTransport(),
		Command:   s.GetCommand(),
		Args:      slices.Clone(s.GetArgs()),
		Env:       sec.Env,
		URL:       s.GetUrl(),
		Headers:   sec.Headers,
	})
	if err != nil {
		return nil, nil, nil, err
	}
	tools, _, err := cl.ListTools(cctx)
	if err != nil {
		_ = cl.Close()
		return nil, nil, nil, err
	}
	b.client = cl
	b.tools = tools
	b.active++
	b.lastUsed = time.Now()
	return cl, tools, makeRelease(), nil
}

type hubExposedTool struct {
	Name        string
	Server      *apppb.McpServer
	Backend     *hubBackend
	RemoteName  string
	Description string
	InputSchema json.RawMessage
}

func sanitizeHubPart(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			out.WriteByte(c)
		} else {
			out.WriteByte('_')
		}
	}
	if out.Len() == 0 {
		return "tool"
	}
	return out.String()
}

func (h *mcpHub) collectTools(ctx context.Context, servers []*apppb.McpServer) []hubExposedTool {
	used := map[string]bool{}
	var out []hubExposedTool
	for _, s := range servers {
		b := h.getBackend(s)
		_, tools, release, err := h.connectBackend(ctx, s, b)
		if err != nil {
			slog.Warn("mcp hub: backend unavailable", "server", s.GetName(), "err", err)
			continue
		}
		release()
		disabled := map[string]bool{}
		for _, dt := range s.GetDisabledTools() {
			disabled[dt] = true
		}
		prefix := sanitizeHubPart(s.GetName()) + "__"
		for _, t := range tools {
			if disabled[t.Name] {
				continue
			}
			base := prefix + sanitizeHubPart(t.Name)
			name := base
			for i := 2; used[name]; i++ {
				name = fmt.Sprintf("%s_%d", base, i)
			}
			used[name] = true
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			out = append(out, hubExposedTool{
				Name:        name,
				Server:      s,
				Backend:     b,
				RemoteName:  t.Name,
				Description: t.Description,
				InputSchema: schema,
			})
		}
	}
	return out
}

func (h *mcpHub) handleRPC(ctx context.Context, agentID, cwd, method string, params json.RawMessage) (any, *hubRPCError) {
	switch method {
	case "initialize":
		servers, onDemand, err := h.routeState(ctx, agentID, cwd)
		if err != nil {
			return nil, &hubRPCError{Code: -32000, Message: err.Error()}
		}
		var names []string
		for _, s := range servers {
			names = append(names, s.GetName())
		}
		instr := "Vandra MCP Hub aggregates external MCP servers."
		if len(names) > 0 {
			instr = "Tools of " + strings.Join(names, ", ") + "."
			if onDemand {
				instr += " When many tools are attached, use find_tools to discover schemas and call_tool to invoke them."
			}
		}
		return map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "vandra-mcp-hub", "version": "1"},
			"instructions":    instr,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		servers, onDemand, err := h.routeState(ctx, agentID, cwd)
		if err != nil {
			return nil, &hubRPCError{Code: -32603, Message: err.Error()}
		}
		all := h.collectTools(ctx, servers)
		if onDemand && len(all) > mcpHubOnDemandOver {
			return map[string]any{"tools": hubOnDemandMetaTools(servers, all)}, nil
		}
		listed := make([]map[string]any, 0, len(all))
		for _, t := range all {
			listed = append(listed, map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"inputSchema": t.InputSchema,
			})
		}
		return map[string]any{"tools": listed}, nil
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(params, &call); err != nil || call.Name == "" {
			return nil, &hubRPCError{Code: -32602, Message: "invalid tools/call params"}
		}
		servers, _, err := h.routeState(ctx, agentID, cwd)
		if err != nil {
			return nil, &hubRPCError{Code: -32603, Message: err.Error()}
		}
		all := h.collectTools(ctx, servers)
		switch call.Name {
		case "find_tools":
			return hubRunFindTools(all, call.Arguments), nil
		case "call_tool":
			return h.hubRunCallTool(ctx, all, call.Arguments), nil
		default:
			return h.invokeExposed(ctx, all, call.Name, call.Arguments), nil
		}
	default:
		return nil, &hubRPCError{Code: -32601, Message: "method not found"}
	}
}

func hubOnDemandMetaTools(servers []*apppb.McpServer, all []hubExposedTool) []map[string]any {
	var names []string
	for _, s := range servers {
		names = append(names, s.GetName())
	}
	summary := fmt.Sprintf("Search %d tools across %s. Returns matching tool names, descriptions, and JSON input schemas.", len(all), strings.Join(names, ", "))
	return []map[string]any{
		{
			"name":        "find_tools",
			"description": summary,
			"inputSchema": json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Keywords to search for (empty lists all tool names)"},"server":{"type":"string","description":"Optional server name filter"}}}`),
		},
		{
			"name":        "call_tool",
			"description": "Invoke any tool returned by find_tools by its full hub name (<server>__<tool>).",
			"inputSchema": json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"arguments":{"type":"object"}},"required":["name"]}`),
		},
	}
}

func hubRunFindTools(all []hubExposedTool, rawArgs json.RawMessage) map[string]any {
	var args struct {
		Query  string `json:"query"`
		Server string `json:"server"`
	}
	_ = json.Unmarshal(rawArgs, &args)
	if len(args.Query) > mcpHubMaxQueryBytes {
		args.Query = args.Query[:mcpHubMaxQueryBytes]
	}
	query := strings.ToLower(strings.TrimSpace(args.Query))
	serverFilter := strings.ToLower(strings.TrimSpace(args.Server))
	words := strings.Fields(query)

	type scored struct {
		tool  hubExposedTool
		score int
	}
	var matches []scored
	for _, t := range all {
		if serverFilter != "" && strings.ToLower(t.Server.GetName()) != serverFilter {
			continue
		}
		if len(words) == 0 {
			matches = append(matches, scored{tool: t, score: 1})
			continue
		}
		nameLower := strings.ToLower(t.Name)
		descLower := strings.ToLower(t.Description)
		score := 0
		if nameLower == query {
			score += 100
		}
		for _, w := range words {
			if strings.Contains(nameLower, w) {
				score += 3
			} else if strings.Contains(descLower, w) {
				score += 1
			}
		}
		if score > 0 {
			matches = append(matches, scored{tool: t, score: score})
		}
	}
	slices.SortStableFunc(matches, func(a, b scored) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return strings.Compare(a.tool.Name, b.tool.Name)
	})
	var b strings.Builder
	if len(matches) == 0 {
		fmt.Fprintf(&b, "No matching tools found. Available tools (%d):\n", len(all))
		for _, t := range all {
			fmt.Fprintf(&b, "- %s\n", t.Name)
		}
	} else {
		for i, m := range matches {
			if i >= mcpHubMaxFindFull+mcpHubMaxFindBrief {
				fmt.Fprintf(&b, "... and %d more.\n", len(matches)-i)
				break
			}
			if i < mcpHubMaxFindFull && len(words) > 0 {
				fmt.Fprintf(&b, "### %s\n%s\nSchema: %s\n\n", m.tool.Name, firstLine(m.tool.Description), string(m.tool.InputSchema))
			} else {
				fmt.Fprintf(&b, "- %s: %s\n", m.tool.Name, firstLine(m.tool.Description))
			}
		}
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": b.String()}},
	}
}

func (h *mcpHub) hubRunCallTool(ctx context.Context, all []hubExposedTool, rawArgs json.RawMessage) map[string]any {
	var args struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Name) == "" {
		return hubToolError("call_tool requires name")
	}
	return h.invokeExposed(ctx, all, strings.TrimSpace(args.Name), args.Arguments)
}

func (h *mcpHub) invokeExposed(ctx context.Context, all []hubExposedTool, name string, args json.RawMessage) map[string]any {
	var target *hubExposedTool
	for i := range all {
		if all[i].Name == name {
			target = &all[i]
			break
		}
	}
	if target == nil {
		return hubToolError("unknown or disabled tool: " + name)
	}
	cl, _, release, err := h.connectBackend(ctx, target.Server, target.Backend)
	if err != nil {
		return hubToolError("backend error: " + err.Error())
	}
	defer release()
	timeout := mcpHubDefaultCall
	if target.Server.GetCallTimeoutSec() > 0 {
		timeout = time.Duration(target.Server.GetCallTimeoutSec()) * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	text, err := cl.CallTool(cctx, target.RemoteName, args)
	if err != nil {
		if errors.Is(err, mcpclient.ErrTransportClosed) || cl.Closed() {
			target.Backend.invalidateClient(cl)
		}
		return hubToolError(err.Error())
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
	}
}

func hubToolError(msg string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": msg}},
		"isError": true,
	}
}
