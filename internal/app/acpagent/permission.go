package acpagent

import (
	"context"
	"errors"
	"fmt"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/acp"
	"github.com/Bowl42/vandra/internal/apppb"
)

var errNoTurn = errors.New("the session is not running a turn")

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
	if p.open.mode(s.Native) != mode {
		if err := p.p.SetMode(ctx, s.Native, mode); err != nil {
			return err
		}
		p.open.setMode(s.Native, mode)
	}
	rec.setLevel(s.Permission)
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
