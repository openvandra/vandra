package pi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestPiMCPBridgeDiscoversAndCallsExternalTools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "secret-value" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, req.ID)
		case "tools/list":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"echo","description":"Echoes text","inputSchema":{"type":"object"}},{"name":"drop","description":"Disabled tool","inputSchema":{"type":"object"}}]}}`, req.ID)
		case "tools/call":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"ran %s"}]}}`, req.ID, req.Params.Name)
		}
	}))
	defer srv.Close()

	secFile := filepath.Join(t.TempDir(), "sec.json")
	if err := os.WriteFile(secFile, []byte(`{"headers":{"X-Key":"secret-value"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bridge := startMCPBridge(t.Context(), t.TempDir(), []app.MCPServer{{
		ID:                "1",
		Name:              "docs",
		Transport:         apppb.McpTransport_MCP_TRANSPORT_HTTP,
		URL:               srv.URL,
		SecretFile:        secFile,
		DisabledTools:     []string{"drop"},
		StartupTimeoutSec: 5,
		CallTimeoutSec:    5,
	}})
	if bridge == nil {
		t.Fatal("expected non-nil mcpBridge")
	}
	defer bridge.close()

	tools := bridge.tools()
	if len(tools) != 1 || tools[0].Name != "mcp__docs__echo" || !tools[0].RawName {
		t.Fatalf("tools = %+v", tools)
	}
	out, err, handled := bridge.call(t.Context(), "mcp__docs__echo", json.RawMessage(`{"x":1}`))
	if !handled || err != nil || out != "ran echo" {
		t.Fatalf("call = %q, %v, %v", out, err, handled)
	}
	if _, _, handled := bridge.call(t.Context(), "session_list", nil); handled {
		t.Fatal("bridge claimed built-in Vandra tool")
	}
}

func TestPiTurnConfigFileSupportsLargeToolCatalogOutsideEnv(t *testing.T) {
	cfg := newTurnConfig(levelFull, nil)
	desc := strings.Repeat("d", 512)
	for i := range 240 {
		cfg.Tools = append(cfg.Tools, turnTool{
			Name:        fmt.Sprintf("mcp__big__tool_%03d", i),
			Description: desc,
			Parameters:  json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
			RawName:     true,
		})
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) <= 140<<10 {
		t.Fatalf("synthetic catalog size = %d, expected > 140 KiB", len(raw))
	}
	path, err := cfg.writeConfigFile(t.TempDir())
	if err != nil {
		t.Fatalf("writeConfigFile: %v", err)
	}
	defer func() { _ = os.Remove(path) }()
	envEntry := "VANDRA_PI_FILE=" + path
	if len(envEntry) > 4096 {
		t.Fatalf("env entry unexpectedly large: %d bytes", len(envEntry))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config file mode = %o, want 0600", info.Mode().Perm())
	}
	gotBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded turnConfig
	if err := json.Unmarshal(gotBytes, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Tools) != 240 {
		t.Fatalf("decoded tools = %d, want 240", len(decoded.Tools))
	}

	// Exceeding maxTurnConfigBytes fails cleanly before subprocess launch.
	oversized := newTurnConfig(levelFull, nil)
	oversized.Tools = append(oversized.Tools, turnTool{
		Name:        "huge",
		Description: strings.Repeat("x", maxTurnConfigBytes+1),
		Parameters:  json.RawMessage(`{"type":"object"}`),
	})
	if _, err := oversized.writeConfigFile(t.TempDir()); err == nil {
		t.Fatal("expected oversized turnConfig to fail")
	}
}

func TestPiReattachRestoresAuthorizedMCPRoutes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`, req.ID)
		case "tools/list":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"echo","description":"Echo","inputSchema":{"type":"object"}},{"name":"later_added","description":"Not authorized before detach","inputSchema":{"type":"object"}}]}}`, req.ID)
		case "tools/call":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"content":[{"type":"text","text":"reattached:%s"}]}}`, req.ID, req.Params.Name)
		}
	}))
	defer srv.Close()

	servers := []app.MCPServer{{
		ID:                "1",
		Name:              "docs",
		Transport:         apppb.McpTransport_MCP_TRANSPORT_HTTP,
		URL:               srv.URL,
		StartupTimeoutSec: 5,
		CallTimeoutSec:    5,
	}}
	// Simulate keptTurn serialized before detach: only mcp__docs__echo was authorized.
	kept := keptTurn{
		Config:     turnConfig{Token: "tok", Level: levelFull},
		Path:       filepath.Join(t.TempDir(), "session.jsonl"),
		Cwd:        t.TempDir(),
		MCPServers: servers,
		MCPTools:   []string{"mcp__docs__echo"},
	}
	tagBytes, err := json.Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}
	var restored keptTurn
	if err := json.Unmarshal(tagBytes, &restored); err != nil {
		t.Fatal(err)
	}
	bridge := startMCPBridgeAllowed(t.Context(), restored.Cwd, restored.MCPServers, restored.MCPTools)
	if bridge == nil {
		t.Fatal("expected restored mcpBridge")
	}
	defer bridge.close()

	out := &recorder{}
	tr := &turn{out: out, config: restored.Config, mcp: bridge}
	rawReply := tr.run(t.Context(), marked{Token: "tok", Kind: "call", Tool: "mcp__docs__echo", Args: json.RawMessage(`{}`)})
	var reply struct {
		OK   bool   `json:"ok"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(rawReply), &reply); err != nil || !reply.OK || reply.Text != "reattached:echo" {
		t.Fatalf("reattached external MCP call = %s (err=%v), want ok reattached:echo", rawReply, err)
	}
	// Tool added to server after detach must not be routed by the restored bridge.
	if _, _, handled := bridge.call(t.Context(), "mcp__docs__later_added", json.RawMessage(`{}`)); handled {
		t.Fatal("restored bridge routed unauthorized tool")
	}
}
