package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestWriteMCPConfigBuildsClaudeConfigAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	secFile := filepath.Join(dir, "secret.json")
	if err := os.WriteFile(secFile, []byte(`{"env":{"TOKEN":"env-secret"},"headers":{"Authorization":"Bearer tok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s1.sock")
	servers := []app.MCPServer{
		{ID: "a", Name: "local", Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO, Command: "npx", Args: []string{"-y", "srv"}, SecretFile: secFile, CallTimeoutSec: 45},
		{ID: "b", Name: "remote", Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP, URL: "https://mcp.example/http", SecretFile: secFile},
		{ID: "c", Name: "stream", Transport: apppb.McpTransport_MCP_TRANSPORT_SSE, URL: "https://mcp.example/sse", SecretFile: secFile},
	}

	path, err := writeMCPConfig(socket, servers)
	if err != nil {
		t.Fatalf("writeMCPConfig: %v", err)
	}
	if path == "" {
		t.Fatal("expected config file path")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.MCPServers["local"]["type"] != "stdio" || parsed.MCPServers["local"]["command"] != "npx" || parsed.MCPServers["local"]["timeout"] != float64(45000) {
		t.Fatalf("local entry = %v", parsed.MCPServers["local"])
	}
	if parsed.MCPServers["remote"]["type"] != "http" || parsed.MCPServers["remote"]["url"] != "https://mcp.example/http" {
		t.Fatalf("remote entry = %v", parsed.MCPServers["remote"])
	}
	if parsed.MCPServers["stream"]["type"] != "sse" || parsed.MCPServers["stream"]["url"] != "https://mcp.example/sse" {
		t.Fatalf("stream entry = %v", parsed.MCPServers["stream"])
	}

	a := &Agent{Projects: dir}
	args := a.args(app.SessionRef{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Cwd: dir}, nil, path)
	if !slices.Contains(args, "--mcp-config") || !slices.Contains(args, path) {
		t.Fatalf("args missing --mcp-config: %v", args)
	}

	// Empty server list removes the file and omits the flag.
	emptyPath, err := writeMCPConfig(socket, nil)
	if err != nil || emptyPath != "" {
		t.Fatalf("empty writeMCPConfig = %q, %v", emptyPath, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected config file removed, stat err = %v", err)
	}
}
