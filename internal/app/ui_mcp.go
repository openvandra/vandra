package app

import (
	"context"
	"encoding/json"
	"io"

	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/mcp"
)

// ServeCardMCP serves only the card renderer over stdio. The helper has no
// Node connection. Its bounded surface cache lives for one MCP session.
func ServeCardMCP(ctx context.Context, in io.Reader, out io.Writer) error {
	return mcp.ServeStdio(ctx, &cardRenderer{session: uri.NewID().String()}, in, out)
}

type cardRenderer struct {
	app     App
	session string
}

func (*cardRenderer) Tools(context.Context) ([]mcp.Tool, error) {
	method, _ := api.Node.ByTool("ui_show")
	return []mcp.Tool{{
		Name: method.Tool(), Description: method.Description, InputSchema: api.Schema(method.Input),
		Annotations: &mcp.Annotations{ReadOnlyHint: true, OpenWorldHint: false},
	}}, nil
}

func (r *cardRenderer) Call(ctx context.Context, _ mcp.Tool, args json.RawMessage) (json.RawMessage, error) {
	result, err := r.app.uiShowTool(ctx, r.session, args)
	return json.RawMessage(result), err
}
