package acpagent

import (
	"context"
	"errors"
	"fmt"

	"github.com/Bowl42/vandra/internal/app"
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
	if _, running := a.sinks.get(s.Native).(*recorder); p == nil || s.Native == "" || !running {
		return errNoTurn
	}
	if p.open.mode(s.Native) == mode {
		return nil
	}
	if err := p.p.SetMode(ctx, s.Native, mode); err != nil {
		return err
	}
	p.open.setMode(s.Native, mode)
	return nil
}
