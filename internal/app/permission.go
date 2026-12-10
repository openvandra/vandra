package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// PermissionChanger is an Agent that can change the level of a session
// within the turn it is running. Agents without it take a change from the
// next turn.
type PermissionChanger interface {
	// SetPermission puts s.Permission in force in the turn s is running.
	SetPermission(ctx context.Context, s SessionRef) error
}

func hasLevel(agent Agent, id string) bool {
	return slices.ContainsFunc(levelsOf(agent), func(l *apppb.PermissionLevel) bool { return l.GetId() == id })
}

// levelIDs names agent's permission levels, as a model passes them, the
// least risky first.
func levelIDs(agent Agent) string {
	var ids []string
	for _, l := range levelsOf(agent) {
		ids = append(ids, l.GetId())
	}
	return strings.Join(ids, ", ")
}

// noLevel refuses a level agent named has not.
func noLevel(name string, agent Agent, level string) error {
	return invalid(fmt.Sprintf("agent %s has no permission level %q; its levels, the least risky first: %s", name, level, levelIDs(agent)))
}

func defaultLevel(agent Agent) string {
	if ls := agent.Permissions(); len(ls) > 0 {
		return ls[0].GetId()
	}
	return ""
}

// choosePermission sets s to run at level, or at the agent's default.
func choosePermission(s *apppb.Session, agent Agent, level string) error {
	if level == "" {
		level = defaultLevel(agent)
	} else if !hasLevel(agent, level) {
		return noLevel(s.GetAgent(), agent, level)
	}
	s.Permission = level
	s.PermissionRevision++
	return nil
}

func (a *App) setPermission(tx state.Tx, m *apppb.SetPermission) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	agent := a.agent(s.GetAgent())
	if agent == nil {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
	}
	if m.GetRevision() != s.GetPermissionRevision() {
		return &state.Rejection{Code: "stale", Message: "the permission changed since"}
	}
	if m.GetLevel() == "" {
		return invalid("level must be set")
	}
	if err := choosePermission(s, agent, m.GetLevel()); err != nil {
		return err
	}
	a.touch(s.GetId())
	if err := saveSession(tx, s); err != nil || m.GetLevel() != dangerous {
		return err
	}
	return a.approveWaiting(tx, s.GetId())
}

// applied records that level, chosen at revision, is in force, unless a
// later choice already is.
func applied(s *apppb.Session, level string, revision int64, err error) {
	if cur := s.GetApplied(); cur != nil && cur.GetRevision() > revision {
		return
	}
	if err != nil {
		if s.Applied == nil {
			s.Applied = &apppb.AppliedPermission{}
		}
		s.Applied.Error = err.Error()
		return
	}
	s.Applied = &apppb.AppliedPermission{Level: level, Revision: revision}
}

// change is a level to put in force within a running turn.
type change struct {
	agent PermissionChanger
	ref   SessionRef
	// level is the session's, which ref names as the agent runs it.
	level    string
	revision int64
}

// pendingChange returns the change t should take, if its agent can take it
// now and none is under way. Called with a.mu held.
func pendingChange(t *turn, s *apppb.Session) *change {
	c, ok := as[PermissionChanger](t.agent)
	if !ok || t.changing || t.ctx.Err() != nil || s.GetPermissionRevision() <= t.revision {
		return nil
	}
	r := ref(s)
	if t.record.GetGuest() != nil && !t.managed {
		var err error
		r.Permission, err = guestPermission(t.agent, r.Permission)
		if err != nil {
			return nil
		}
	}
	level := runAt(t.agent, &r)
	t.changing = true
	return &change{agent: c, ref: r, level: level, revision: s.GetPermissionRevision()}
}

// applyChange puts c in force in t and records the outcome; a failure
// leaves the change to the next turn.
func (a *App) applyChange(ctx context.Context, id string, t *turn, c *change) {
	err := c.agent.SetPermission(t.ctx, c.ref)
	if t.ctx.Err() != nil {
		// The turn ended first; the next one starts at the new level.
		a.mu.Lock()
		t.changing = false
		a.mu.Unlock()
		return
	}
	endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	_ = a.srv.Update(endCtx, func(tx state.Tx) error {
		s, err2 := loadSession(tx, id)
		if err2 != nil {
			return err2
		}
		applied(s, c.level, c.revision, err)
		return saveSession(tx, s)
	})
	a.mu.Lock()
	t.changing = false
	t.revision = max(t.revision, c.revision)
	a.mu.Unlock()
	a.touch(id) // in case it changed again meanwhile
}

func (o *output) Applied() error {
	return o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		applied(s, o.t.level, o.t.startRevision, nil)
		return saveSession(tx, s)
	})
}

func (o *output) Moved(level string) error {
	if o.t.record.GetGuest() != nil && !o.t.managed {
		allowed, err := guestPermission(o.t.agent, level)
		if err != nil {
			return err
		}
		if allowed != level {
			return errors.New("app: guest turn cannot move to an automatic permission level")
		}
		return nil
	}
	if !hasLevel(o.t.agent, level) {
		return errors.New("app: agent moved to a permission level it does not offer: " + level)
	}
	var revision int64
	err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		if s.GetPermission() == dangerous && level == riskiest(o.t.agent) {
			// Where Dangerous runs it: the session stays at Dangerous.
			level = dangerous
		}
		if s.GetPermission() != level {
			s.Permission = level
			s.PermissionRevision++
		}
		revision = s.GetPermissionRevision()
		applied(s, level, revision, nil)
		return saveSession(tx, s)
	})
	if err == nil {
		o.a.mu.Lock()
		o.t.revision = max(o.t.revision, revision)
		o.a.mu.Unlock()
	}
	return err
}

func guestPermission(agent Agent, level string) (string, error) {
	for _, l := range agent.Permissions() {
		if l.GetId() == level && l.GetRisk() == apppb.PermissionRisk_PERMISSION_RISK_ASK {
			return level, nil
		}
	}
	for _, l := range agent.Permissions() {
		if l.GetRisk() == apppb.PermissionRisk_PERMISSION_RISK_ASK {
			return l.GetId(), nil
		}
	}
	return "", &state.Rejection{Code: "unavailable", Message: "the agent has no asking permission level"}
}
