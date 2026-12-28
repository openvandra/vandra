package acpagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestBuildMCPServersRespectsCapabilitiesAndPreservesVandra(t *testing.T) {
	secFile := filepath.Join(t.TempDir(), "sec.json")
	if err := os.WriteFile(secFile, []byte(`{"env":{"B":"2","A":"1"},"headers":{"X-B":"2","Authorization":"Bearer x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	builtin := acp.McpServer(`{"name":"vandra","command":"/bin/vandra","args":["acp-mcp"],"env":[]}`)
	external := []app.MCPServer{
		{ID: "1", Name: "stdio_srv", Transport: apppb.McpTransport_MCP_TRANSPORT_STDIO, Command: "cmd", Args: []string{"a"}, SecretFile: secFile},
		{ID: "2", Name: "http_srv", Transport: apppb.McpTransport_MCP_TRANSPORT_HTTP, URL: "https://mcp.example/http", SecretFile: secFile},
		{ID: "3", Name: "sse_srv", Transport: apppb.McpTransport_MCP_TRANSPORT_SSE, URL: "https://mcp.example/sse", SecretFile: secFile},
	}

	// Only HTTP supported (no SSE): builtin + stdio + http = 3.
	got, err := buildMCPServers(builtin, external, acp.McpCapabilities{HTTP: true, SSE: false})
	if err != nil {
		t.Fatalf("buildMCPServers: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3: %s", len(got), got)
	}
	var stdioEntry struct {
		Name    string      `json:"name"`
		Command string      `json:"command"`
		Env     []nameValue `json:"env"`
	}
	if err := json.Unmarshal(got[1], &stdioEntry); err != nil {
		t.Fatal(err)
	}
	if stdioEntry.Name != "stdio_srv" || len(stdioEntry.Env) != 2 || stdioEntry.Env[0].Name != "A" || stdioEntry.Env[1].Name != "B" {
		t.Fatalf("stdio entry = %+v", stdioEntry)
	}
	var httpEntry struct {
		Type    string      `json:"type"`
		Name    string      `json:"name"`
		URL     string      `json:"url"`
		Headers []nameValue `json:"headers"`
	}
	if err := json.Unmarshal(got[2], &httpEntry); err != nil {
		t.Fatal(err)
	}
	if httpEntry.Type != "http" || httpEntry.Name != "http_srv" || len(httpEntry.Headers) != 2 || httpEntry.Headers[0].Name != "Authorization" {
		t.Fatalf("http entry = %+v", httpEntry)
	}

	// Both HTTP and SSE supported: 4 servers.
	all, err := buildMCPServers(builtin, external, acp.McpCapabilities{HTTP: true, SSE: true})
	if err != nil || len(all) != 4 {
		t.Fatalf("all = %d, %v", len(all), err)
	}
}
