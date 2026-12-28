package pi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/mcpclient"
)

const (
	mcpConnectTimeout = 10 * time.Second
	maxPiMCPTools     = 256
	maxPiMCPToolBytes = 1 << 20
)

type mcpToolRoute struct {
	client      *mcpclient.Client
	remote      string
	callTimeout time.Duration
}

// mcpBridge connects to enabled external MCP servers for one pi turn,
// exposes their tools to Vandra's pi extension, and dispatches tool calls.
type mcpBridge struct {
	clients []*mcpclient.Client
	routes  map[string]mcpToolRoute
	offered []turnTool
}

func startMCPBridge(ctx context.Context, cwd string, servers []app.MCPServer) *mcpBridge {
	return startMCPBridgeAllowed(ctx, cwd, servers, nil)
}

func startMCPBridgeAllowed(ctx context.Context, cwd string, servers []app.MCPServer, allowed []string) *mcpBridge {
	if len(servers) == 0 {
		return nil
	}
	var allowSet map[string]bool
	if allowed != nil {
		allowSet = make(map[string]bool, len(allowed))
		for _, n := range allowed {
			allowSet[n] = true
		}
	}
	b := &mcpBridge{routes: map[string]mcpToolRoute{}}
	totalBytes := 0
	for _, s := range servers {
		if len(b.offered) >= maxPiMCPTools || totalBytes >= maxPiMCPToolBytes {
			break
		}
		sec, err := app.ReadMCPSecrets(s.SecretFile)
		if err != nil {
			slog.Warn("pi: reading MCP server secrets failed", "server", s.Name, "err", err)
			continue
		}
		startup := mcpConnectTimeout
		if s.StartupTimeoutSec > 0 {
			startup = time.Duration(s.StartupTimeoutSec) * time.Second
		}
		cctx, cancel := context.WithTimeout(ctx, startup)
		cl, err := mcpclient.Connect(cctx, mcpclient.ServerConfig{
			Name:      s.Name,
			Transport: s.Transport,
			Command:   s.Command,
			Args:      slices.Clone(s.Args),
			Env:       sec.Env,
			URL:       s.URL,
			Headers:   sec.Headers,
			Dir:       cwd,
		})
		if err != nil {
			cancel()
			slog.Warn("pi: connecting to external MCP server failed", "server", s.Name, "err", err)
			continue
		}
		tools, _, err := cl.ListTools(cctx)
		cancel()
		if err != nil {
			_ = cl.Close()
			slog.Warn("pi: listing external MCP server tools failed", "server", s.Name, "err", err)
			continue
		}
		disabled := map[string]bool{}
		for _, dt := range s.DisabledTools {
			disabled[dt] = true
		}
		var callTimeout time.Duration
		if s.CallTimeoutSec > 0 {
			callTimeout = time.Duration(s.CallTimeoutSec) * time.Second
		}
		added := false
		prefix := "mcp__" + sanitizeToolPart(s.Name) + "__"
		for _, t := range tools {
			if disabled[t.Name] {
				continue
			}
			if len(b.offered) >= maxPiMCPTools {
				break
			}
			name := uniqueToolName(b.routes, prefix+sanitizeToolPart(t.Name))
			if allowSet != nil && !allowSet[name] {
				continue
			}
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			toolBytes := len(name) + len(t.Description) + len(schema) + 64
			if totalBytes+toolBytes > maxPiMCPToolBytes {
				break
			}
			totalBytes += toolBytes
			b.routes[name] = mcpToolRoute{client: cl, remote: t.Name, callTimeout: callTimeout}
			b.offered = append(b.offered, turnTool{
				Name:        name,
				Description: t.Description,
				Parameters:  schema,
				RawName:     true,
			})
			added = true
		}
		if added {
			b.clients = append(b.clients, cl)
		} else {
			_ = cl.Close()
		}
	}
	if len(b.clients) == 0 {
		return nil
	}
	return b
}

func (b *mcpBridge) toolNames() []string {
	if b == nil || len(b.offered) == 0 {
		return nil
	}
	names := make([]string, len(b.offered))
	for i, t := range b.offered {
		names[i] = t.Name
	}
	return names
}

func (b *mcpBridge) tools() []turnTool {
	if b == nil {
		return nil
	}
	return b.offered
}

func (b *mcpBridge) call(ctx context.Context, name string, args json.RawMessage) (string, error, bool) {
	if b == nil {
		return "", nil, false
	}
	route, ok := b.routes[name]
	if !ok {
		return "", nil, false
	}
	callCtx := ctx
	if route.callTimeout > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, route.callTimeout)
		defer cancel()
	}
	text, err := route.client.CallTool(callCtx, route.remote, args)
	return text, err, true
}

func (b *mcpBridge) close() {
	if b == nil {
		return
	}
	for _, cl := range b.clients {
		_ = cl.Close()
	}
	b.clients = nil
}

func sanitizeToolPart(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			out.WriteByte(c)
		} else {
			out.WriteByte('_')
		}
	}
	if out.Len() == 0 {
		return "tool"
	}
	return out.String()
}

func uniqueToolName(used map[string]mcpToolRoute, base string) string {
	if _, exists := used[base]; !exists {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s_%d", base, i)
		if _, exists := used[cand]; !exists {
			return cand
		}
	}
}
