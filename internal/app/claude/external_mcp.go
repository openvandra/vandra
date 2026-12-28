package claude

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

const mcpConfigSuffix = ".mcp.json"

// mcpConfigJSON builds Claude Code's --mcp-config JSON payload for servers.
func mcpConfigJSON(servers []app.MCPServer) ([]byte, error) {
	entries := make(map[string]any, len(servers))
	for _, s := range servers {
		sec, err := app.ReadMCPSecrets(s.SecretFile)
		if err != nil {
			return nil, err
		}
		entry := map[string]any{}
		switch s.Transport {
		case apppb.McpTransport_MCP_TRANSPORT_STDIO:
			entry["type"] = "stdio"
			entry["command"] = s.Command
			args := s.Args
			if args == nil {
				args = []string{}
			}
			entry["args"] = args
			if len(sec.Env) > 0 {
				entry["env"] = sec.Env
			}
		case apppb.McpTransport_MCP_TRANSPORT_HTTP:
			entry["type"] = "http"
			entry["url"] = s.URL
			if len(sec.Headers) > 0 {
				entry["headers"] = sec.Headers
			}
		case apppb.McpTransport_MCP_TRANSPORT_SSE:
			entry["type"] = "sse"
			entry["url"] = s.URL
			if len(sec.Headers) > 0 {
				entry["headers"] = sec.Headers
			}
		default:
			continue
		}
		if s.CallTimeoutSec > 0 {
			entry["timeout"] = int(s.CallTimeoutSec) * 1000
		}
		entries[s.Name] = entry
	}
	if len(entries) == 0 {
		return nil, nil
	}
	return json.Marshal(map[string]any{"mcpServers": entries})
}

// writeMCPConfig writes a private 0600 --mcp-config file beside socket when
// servers is non-empty, or removes any previous file when empty.
func writeMCPConfig(socket string, servers []app.MCPServer) (string, error) {
	path := socket + mcpConfigSuffix
	if len(servers) == 0 {
		_ = os.Remove(path)
		return "", nil
	}
	b, err := mcpConfigJSON(servers)
	if err != nil || len(b) == 0 {
		_ = os.Remove(path)
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcp-*.json")
	if err != nil {
		return "", err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", err
	}
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return path, nil
}
