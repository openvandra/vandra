package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/openvandra/vandra/internal/mcp"
)

// ServeMCP serves the Model Context Protocol over in and out, as an MCP
// client starts a stdio server: its tools are the token's methods, each
// call one call of the API.
func (c *Client) ServeMCP(ctx context.Context, in io.Reader, out io.Writer) error {
	return mcp.ServeStdio(ctx, mcpBackend{c}, in, out)
}

// mcpBackend calls the tools over the Node's HTTP API.
type mcpBackend struct{ c *Client }

func (b mcpBackend) Tools(ctx context.Context) ([]mcp.Tool, error) {
	doc, err := b.c.OpenAPI(ctx)
	if err != nil {
		return nil, err
	}
	return mcp.ToolsFromOpenAPI(doc)
}

func (b mcpBackend) Call(ctx context.Context, tool mcp.Tool, args json.RawMessage) (json.RawMessage, error) {
	answer, err := b.c.Call(ctx, tool.Method, args)
	var e *Error
	if err != nil && !errors.As(err, &e) {
		return nil, errors.New("the Node could not be reached: " + err.Error())
	}
	return answer, err
}
