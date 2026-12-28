package codex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestWithMCPServersBuildsStdioAndHTTPAndSkipsSSE(t *testing.T) {
	secFile := filepath.Join(t.TempDir(), "sec.json")
	if err := os.WriteFile(secFile, []byte(`{"env":{"K":"V"},"headers":{"Authorization":"Bearer secret"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	params := threadPolicy(app.SessionRef{Cwd: "/w"})
	err := withMCPServers(params, []app.MCPServer{
		{ID: "1", Name: "fs", Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO, Command: "npx", Args: []string{"-y", "fs"}, SecretFile: secFile, DisabledTools: []string{"rm"}, StartupTimeoutSec: 20, CallTimeoutSec: 90},
		{ID: "2", Name: "linear", Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP, URL: "https://mcp.example/linear", SecretFile: secFile},
		{ID: "3", Name: "legacy", Transport: apppb.McpTransport_MCP_TRANSPORT_SSE, URL: "https://mcp.example/sse", SecretFile: secFile},
	})
	if err != nil {
		t.Fatalf("withMCPServers: %v", err)
	}
	cfg := params["config"].(map[string]any)
	servers := cfg["mcp_servers"].(map[string]any)
	if len(servers) != 2 {
		t.Fatalf("expected 2 servers (sse skipped), got %v", servers)
	}
	fs := servers["fs"].(map[string]any)
	if fs["command"] != "npx" || fs["env"].(map[string]string)["K"] != "V" || fs["startup_timeout_sec"] != 20 || fs["tool_timeout_sec"] != 90 {
		t.Fatalf("fs entry = %v", fs)
	}
	if disabled, ok := fs["disabled_tools"].([]string); !ok || len(disabled) != 1 || disabled[0] != "rm" {
		t.Fatalf("fs disabled_tools = %v", fs["disabled_tools"])
	}
	linear := servers["linear"].(map[string]any)
	if linear["url"] != "https://mcp.example/linear" || linear["http_headers"].(map[string]string)["Authorization"] != "Bearer secret" {
		t.Fatalf("linear entry = %v", linear)
	}
}
