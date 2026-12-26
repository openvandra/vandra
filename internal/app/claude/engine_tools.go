package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A requester's tools may grow while its conversation goes on, as a tool
// search loads deferred tools: its run goes on, its Claude Code offered
// the tools added after its own, as an MCP server tells its client its
// tools changed. A run is restarted only for tools that changed or went.

// toolsWait bounds waiting for Claude Code to list the tools offered anew.
const toolsWait = 10 * time.Second

// baseSettings digests how turn asks to be answered but for its tools.
func baseSettings(turn *apppb.BridgeTurn) string {
	sum := sha256.Sum256([]byte(turn.GetModel() + "\x00" + turn.GetEffort() + "\x00" + turn.GetSystem()))
	return hex.EncodeToString(sum[:])
}

func toolDigest(t *apppb.BridgeTool) string {
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(t)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// offers keeps the tools r's Claude Code is offered, as turn names them.
func (r *run) offers(turn *apppb.BridgeTurn) {
	r.base = baseSettings(turn)
	r.offered = make([]app.Tool, 0, len(turn.GetTools()))
	r.tools = make(map[string]string, len(turn.GetTools()))
	r.defs = make(map[string]string, len(turn.GetTools()))
	r.add(turn)
}

// add offers r the tools of turn it is not offered yet, after its own.
func (r *run) add(turn *apppb.BridgeTurn) (added bool) {
	for _, t := range turn.GetTools() {
		if _, ok := r.defs[t.GetName()]; ok {
			continue
		}
		name := engineToolName(t.GetName())
		r.offered = append(r.offered, app.Tool{Name: name, Description: t.GetDescription(), Schema: []byte(t.GetSchema())})
		r.tools[name] = t.GetName()
		r.defs[t.GetName()] = toolDigest(t)
		added = true
	}
	return added
}

// grown tells whether turn asks r to answer as it was started to but
// with more tools, those it is offered the same.
func (r *run) grown(turn *apppb.BridgeTurn, base string) bool {
	if r.base != base {
		return false
	}
	have := 0
	for _, t := range turn.GetTools() {
		d, ok := r.defs[t.GetName()]
		if ok && d != toolDigest(t) {
			return false
		}
		if ok {
			have++
		}
	}
	return have == len(r.defs)
}

// grow offers r's Claude Code the tools turn adds, to answer as settings
// say from now on.
func (r *run) grow(ctx context.Context, turn *apppb.BridgeTurn, settings string) error {
	if r.add(turn) {
		if err := r.p.offer(ctx, r.offered); err != nil {
			return err
		}
	}
	r.settings = settings
	return nil
}

// offer has Claude Code offer tools from now on, returning once it has
// listed them anew: told, as MCP has a server tell its client, that they
// changed, it lists them again, within a turn too.
func (p *process) offer(ctx context.Context, tools []app.Tool) error {
	listed := make(chan struct{})
	p.mu.Lock()
	p.mcp.tools, p.mcp.key, p.mcp.listed = copyTools(tools), toolsKey(tools), listed
	p.mu.Unlock()
	if err := p.send(map[string]any{"type": "control_request", "request_id": newID(), "request": map[string]any{
		"subtype": "mcp_message", "server_name": "vandra",
		"message": map[string]any{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"},
	}}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, toolsWait)
	defer cancel()
	select {
	case <-listed:
		return nil
	case <-ctx.Done():
		return errors.New("claude: the tools offered were not listed anew")
	}
}
