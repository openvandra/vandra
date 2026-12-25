package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

type mcpMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type mcpReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Meta        map[string]any  `json:"_meta,omitempty"`
}

func mcpObject(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return json.RawMessage(`{}`)
	}
	return raw
}

func mcpArguments(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(mcpObject(raw), &object) == nil
}

func mcpResult(text string, failed bool, images ...*apppb.BridgeImage) any {
	content := []any{map[string]any{"type": "text", "text": text}}
	for _, img := range images {
		content = append(content, map[string]any{"type": "image", "mimeType": img.GetMediaType(), "data": base64.StdEncoding.EncodeToString(img.GetData())})
	}
	return map[string]any{"content": content, "isError": failed}
}

func mcpID(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) == nil && len(raw) != 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		b, _ := json.Marshal(id)
		return string(b)
	}
	var compact bytes.Buffer
	_ = json.Compact(&compact, raw)
	return compact.String()
}

func toolsKey(tools []app.Tool) string {
	if len(tools) == 0 {
		return ""
	}
	b, _ := json.Marshal(tools)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func copyTools(tools []app.Tool) []app.Tool {
	tools = slices.Clone(tools)
	for i := range tools {
		tools[i].Schema = slices.Clone(tools[i].Schema)
	}
	return tools
}

func (p *process) mcpHandshake(msg mcpMessage) mcpReply {
	r := mcpReply{JSONRPC: "2.0", ID: msg.ID}
	switch msg.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		if params.ProtocolVersion == "" {
			params.ProtocolVersion = "2025-06-18"
		}
		r.Result = map[string]any{
			"protocolVersion": params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "vandra", "version": "1"},
		}
	case "notifications/initialized", "notifications/cancelled", "ping":
		r.Result = map[string]any{}
	case "tools/list":
		p.mu.Lock()
		offered := p.mcp.tools
		if p.mcp.listed != nil {
			close(p.mcp.listed)
			p.mcp.listed = nil
		}
		p.mu.Unlock()
		tools := make([]mcpTool, 0, len(offered))
		for _, t := range offered {
			schema := t.Schema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tool := mcpTool{Name: t.Name, Description: t.Description, InputSchema: schema}
			if p.mcp.engine {
				// Offered as asked, never left for a search to find.
				tool.Meta = map[string]any{"anthropic/alwaysLoad": true}
			}
			tools = append(tools, tool)
		}
		r.Result = map[string]any{"tools": tools}
	default:
		r.Error = &mcpError{Code: -32601, Message: "Method not found"}
	}
	return r
}
