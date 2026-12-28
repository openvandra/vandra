package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/mcpclient"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type mcpServerTester struct{ a *App }

func classifyProbeError(err error, transport apppb.McpTransport) (state, why string) {
	if errors.Is(err, context.DeadlineExceeded) {
		return "error", "timeout"
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(msg, "HTTP 401") || strings.Contains(msg, "HTTP 403"):
		return "auth", "auth"
	case strings.Contains(lower, "connection refused"):
		return "error", "refused"
	case strings.Contains(lower, "executable file not found") || strings.Contains(lower, "no such file"):
		return "error", "start"
	case strings.Contains(msg, "HTTP "):
		return "error", "http"
	case transport == apppb.McpTransport_MCP_TRANSPORT_STDIO && strings.Contains(lower, "eof"):
		return "error", "start"
	default:
		return "error", "protocol"
	}
}

func (q mcpServerTester) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.TestMcpServer{}
	if proto.Unmarshal(args, m) != nil {
		return nil, invalid("malformed query")
	}
	if !validID(m.GetId()) {
		return nil, invalid("MCP server id must be 26 lowercase base32 characters")
	}
	var (
		srv *apppb.McpServer
		sec MCPSecrets
	)
	err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		srv, err = loadMCPServer(tx, m.GetId())
		if err != nil {
			return err
		}
		if srv.GetSecretVersion() != "" {
			sec, err = ReadMCPSecrets(q.a.mcpSecretFile(srv))
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	probeCtx := ctx
	var cancel context.CancelFunc
	if sec := srv.GetStartupTimeoutSec(); sec > 0 {
		timeout := min(time.Duration(sec)*time.Second, 30*time.Second)
		probeCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	res, err := mcpclient.Probe(probeCtx, mcpclient.ServerConfig{
		Name:      srv.GetName(),
		Transport: srv.GetTransport(),
		Command:   srv.GetCommand(),
		Args:      slices.Clone(srv.GetArgs()),
		Env:       sec.Env,
		URL:       srv.GetUrl(),
		Headers:   sec.Headers,
	})
	out := &apppb.McpServerTestResult{LatencyMs: res.Latency.Milliseconds()}
	if err != nil {
		st, why := classifyProbeError(err, srv.GetTransport())
		out.Ok = false
		out.State = st
		out.Why = why
		out.Error = err.Error()
		return proto.Marshal(out)
	}
	out.Ok = true
	out.State = "ok"
	out.ToolCount = res.ToolCount
	for _, t := range res.Tools {
		out.Tools = append(out.Tools, &apppb.McpServerTool{
			Name:        t.Name,
			Description: t.Description,
		})
	}
	return proto.Marshal(out)
}
