package acpagent

import (
	"encoding/json"
	"slices"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

type nameValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func sortedNameValues(m map[string]string) []nameValue {
	if len(m) == 0 {
		return []nameValue{}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]nameValue, 0, len(keys))
	for _, k := range keys {
		out = append(out, nameValue{Name: k, Value: m[k]})
	}
	return out
}

// buildMCPServers returns the ACP mcpServers list containing Vandra's built-in
// server followed by every enabled external MCP server whose transport the
// agent declares support for (stdio is always supported by ACP; http and sse
// require AgentCapabilities.McpCapabilities).
func buildMCPServers(builtin acp.McpServer, external []app.MCPServer, caps acp.McpCapabilities) ([]acp.McpServer, error) {
	out := []acp.McpServer{builtin}
	for _, s := range external {
		sec, err := app.ReadMCPSecrets(s.SecretFile)
		if err != nil {
			return nil, err
		}
		var payload map[string]any
		switch s.Transport {
		case apppb.McpTransport_MCP_TRANSPORT_STDIO:
			args := s.Args
			if args == nil {
				args = []string{}
			}
			payload = map[string]any{
				"name":    s.Name,
				"command": s.Command,
				"args":    args,
				"env":     sortedNameValues(sec.Env),
			}
		case apppb.McpTransport_MCP_TRANSPORT_HTTP:
			if !caps.HTTP {
				continue
			}
			payload = map[string]any{
				"type":    "http",
				"name":    s.Name,
				"url":     s.URL,
				"headers": sortedNameValues(sec.Headers),
			}
		case apppb.McpTransport_MCP_TRANSPORT_SSE:
			if !caps.SSE {
				continue
			}
			payload = map[string]any{
				"type":    "sse",
				"name":    s.Name,
				"url":     s.URL,
				"headers": sortedNameValues(sec.Headers),
			}
		default:
			continue
		}
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}
