package codex

import (
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// withMCPServers adds enabled external MCP servers to a Codex thread's config
// overrides. Codex supports stdio and Streamable HTTP transports; SSE servers
// are skipped cleanly because Codex does not speak legacy SSE.
func withMCPServers(params map[string]any, servers []app.MCPServer) error {
	if len(servers) == 0 {
		return nil
	}
	entries := map[string]any{}
	for _, s := range servers {
		sec, err := app.ReadMCPSecrets(s.SecretFile)
		if err != nil {
			return err
		}
		switch s.Transport {
		case apppb.McpTransport_MCP_TRANSPORT_STDIO:
			args := s.Args
			if args == nil {
				args = []string{}
			}
			entry := map[string]any{
				"command": s.Command,
				"args":    args,
			}
			if len(sec.Env) > 0 {
				entry["env"] = sec.Env
			}
			applyCodexMCPOptions(entry, s)
			entries[s.Name] = entry
		case apppb.McpTransport_MCP_TRANSPORT_HTTP:
			entry := map[string]any{
				"url": s.URL,
			}
			if len(sec.Headers) > 0 {
				entry["http_headers"] = sec.Headers
			}
			applyCodexMCPOptions(entry, s)
			entries[s.Name] = entry
		}
	}
	if len(entries) == 0 {
		return nil
	}
	cfg, ok := params["config"].(map[string]any)
	if !ok {
		cfg = map[string]any{}
		params["config"] = cfg
	}
	cfg["mcp_servers"] = entries
	return nil
}

func applyCodexMCPOptions(entry map[string]any, s app.MCPServer) {
	if len(s.DisabledTools) > 0 {
		entry["disabled_tools"] = s.DisabledTools
	}
	if s.StartupTimeoutSec > 0 {
		entry["startup_timeout_sec"] = int(s.StartupTimeoutSec)
	}
	if s.CallTimeoutSec > 0 {
		entry["tool_timeout_sec"] = int(s.CallTimeoutSec)
	}
}
