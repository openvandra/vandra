// Package mcp serves a Node's HTTP API methods as Model Context Protocol
// tools: over standard input and output for vandra mcp, and over
// Streamable HTTP at a Node's /mcp. It knows nothing of how a tool is
// called; a Backend does that.
package mcp

import (
	"encoding/json"
	"strings"
)

// Tool is one of a token's methods as an MCP tool: named as a session's
// agent knows it, "." become "_", with the method's request as its input.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations *Annotations    `json:"annotations,omitempty"`
	// Method is the API method the tool calls.
	Method string `json:"-"`
}

// Annotations describe tool effects to the MCP client.
type Annotations struct {
	ReadOnlyHint  bool `json:"readOnlyHint"`
	OpenWorldHint bool `json:"openWorldHint"`
}

// notTools are methods a token may call that are no tools: the catalogue
// answers the whole API's descriptors, for writing a client, far more than
// a model's context holds.
var notTools = map[string]bool{"api.catalogue": true}

// ToolsFromOpenAPI are the methods a Node's OpenAPI document lists, which
// are those its token may call, but for notTools.
func ToolsFromOpenAPI(doc []byte) ([]Tool, error) {
	var d struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Description string `json:"description"`
			RequestBody struct {
				Content map[string]struct {
					Schema json.RawMessage `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		return nil, err
	}
	var tools []Tool
	for path, ops := range d.Paths {
		op, ok := ops["post"]
		method, isMethod := strings.CutPrefix(path, "/api/")
		if !ok || !isMethod || notTools[method] {
			continue
		}
		tools = append(tools, Tool{Name: op.OperationID, Description: op.Description,
			InputSchema: op.RequestBody.Content["application/json"].Schema, Method: method})
	}
	return tools, nil
}
