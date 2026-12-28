package acpagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

var errNoTurn = errors.New("the session is not running a turn")

func (a *Agent) defaultPermission() string {
	for _, l := range a.Levels {
		if l.GetDefault() {
			return l.GetId()
		}
	}
	return a.Levels[0].GetId()
}

// SetPermission puts s's level in force within the turn its session is
// running: the agent takes a mode between its steps, as it does at a
// turn's start, so a person who allows more mid-turn is not asked again.
func (a *Agent) SetPermission(ctx context.Context, s app.SessionRef) error {
	if len(a.Levels) == 0 {
		return fmt.Errorf("%s has no levels", a.cfg.Name)
	}
	mode, ok := a.Modes[s.Permission]
	if !ok {
		return fmt.Errorf("%s has no level %q", a.cfg.Name, s.Permission)
	}
	p := a.cur.Load()
	rec, running := a.sinks.get(s.Native).(*recorder)
	if p == nil || s.Native == "" || !running {
		return errNoTurn
	}
	if err := p.applyMode(ctx, s.Native, mode); err != nil {
		return err
	}
	rec.setLevel(s.Permission)
	a.updateTurnLevel(p, s.Native, s.Permission)
	return nil
}

func (p *proc) applyMode(ctx context.Context, id, mode string) error {
	target := p.open.targetMode(id, mode)
	if p.open.mode(id) == target {
		return nil
	}
	if err := p.p.SetMode(ctx, id, target); err != nil {
		p.open.targetMode(id, "")
		return err
	}
	p.open.reportedMode(id, target)
	return nil
}

// allows says whether level, chosen while a turn ran, allows call
// without asking: an agent may keep asking by the mode its turn began
// in, as Antigravity does. A level that edits without asking allows
// edits; one that does anything, anything. Commands are left to ask,
// whether one is safe being the agent's to judge.
func (a *Agent) allows(level string, call acp.SessionUpdate) bool {
	for _, l := range a.Levels {
		if l.GetId() != level {
			continue
		}
		switch l.GetRisk() {
		case apppb.PermissionRisk_PERMISSION_RISK_FULL:
			return true
		case apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT:
			return deref(call.Kind) == "edit"
		}
	}
	return false
}

// allowOnce is the option of q that allows its call once, if any.
func allowOnce(q acp.RequestPermissionRequest) string {
	for _, o := range q.Options {
		if o.Kind == acp.AllowOnce {
			return o.OptionID
		}
	}
	return ""
}

// nodeTool says call is one of the Node's tools offered to the turn, on
// this session's own MCP server, as agy asks to call them: older agy by a
// title naming the tool, newer agy through call_mcp_tool, naming the
// session's server (exact or with agy's "_<8 lowercase hex>" suffix) and
// the tool in its input and title.
func nodeTool(call acp.SessionUpdate, server string, offered []app.Tool) bool {
	if server == "" {
		return false
	}
	title, kind := deref(call.Title), deref(call.Kind)
	name, ok := strings.CutPrefix(title, "Run mcp_"+server+"_")
	if !ok || kind != "other" {
		var in struct{ ServerName, ToolName string }
		if kind != "execute" || json.Unmarshal(call.RawInput, &in) != nil || !isNodeMCPServer(in.ServerName, server) || title != "MCP Tool "+in.ToolName {
			return false
		}
		name = in.ToolName
	}
	for _, tool := range offered {
		if tool.Name == name {
			return true
		}
	}
	return false
}

// isNodeMCPServer reports whether name is this session's own MCP server:
// exact server or agy's suffixed form "<server>_<8 lowercase hex>".
func isNodeMCPServer(name, server string) bool {
	if server == "" {
		return false
	}
	if name == server {
		return true
	}
	suffix, ok := strings.CutPrefix(name, server+"_")
	if !ok || len(suffix) != 8 {
		return false
	}
	for i := range len(suffix) {
		c := suffix[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
