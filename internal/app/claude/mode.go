package claude

import (
	"context"
	"errors"
	"fmt"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// Levels are Claude Code's permission modes, by the names it reports them
// under, from least risky to most risky.
var levels = []*apppb.PermissionLevel{
	{Id: "plan", Label: "Plan", Description: "Reads and plans; changes nothing until a plan is approved", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY},
	{Id: "default", Label: "Ask", Description: "Asks before editing files or running commands", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK, Default: true},
	{Id: "acceptEdits", Label: "Accept edits", Description: "Edits files without asking; asks before running commands", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
	{Id: "bypassPermissions", Label: "Full access", Description: "Uses Claude Code's full access. Choose Dangerous to approve remaining tool prompts", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL},
}

func (*Agent) Permissions() []*apppb.PermissionLevel { return levels }

// mode is the permission mode s is to run in.
func mode(s app.SessionRef) string {
	if s.Permission == "" {
		return "default"
	}
	return s.Permission
}

func offered(m string) bool {
	for _, l := range levels {
		if l.GetId() == m {
			return true
		}
	}
	return false
}

// setMode switches p to m. Until Claude Code replies, frames may report
// either mode.
func (p *process) setMode(ctx context.Context, m string) error {
	p.mu.Lock()
	if p.mode == m {
		p.mu.Unlock()
		return nil
	}
	p.pending = m
	p.mu.Unlock()
	_, err := p.control(ctx, map[string]any{"subtype": "set_permission_mode", "mode": m})
	p.mu.Lock()
	if p.pending == m {
		p.pending = ""
	}
	if err != nil {
		p.mu.Unlock()
		return fmt.Errorf("claude: permission mode %s: %w", m, err)
	}
	p.mode = m
	p.mu.Unlock()
	p.keep()
	return nil
}

// reported checks a mode Claude Code reports. It returns whether Claude
// Code moved to it by itself rather than at Vandra's asking.
func (p *process) reported(m string) (moved bool) {
	p.mu.Lock()
	if p.known(m) {
		p.mu.Unlock()
		return false
	}
	p.mode = m
	p.mu.Unlock()
	p.keep()
	return true
}

func (p *process) inMode(m string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.known(m)
}

// known reports whether m is the mode p runs in or is switching to. Called
// with p.mu held.
func (p *process) known(m string) bool {
	return m == p.mode || p.pending != "" && m == p.pending
}

var errNoTurn = errors.New("claude: the session is not running a turn")

// SetPermission switches the session's Claude Code to s's level within
// the turn it is running.
func (a *Agent) SetPermission(ctx context.Context, s app.SessionRef) error {
	a.mu.Lock()
	cur := a.procs[s.ID]
	var p *process
	if cur != nil && cur.busy {
		p = cur.proc
	}
	a.mu.Unlock()
	if p == nil {
		return errNoTurn
	}
	return p.setMode(ctx, mode(s))
}
