package claude

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

// carry is how a session's process stands to a turn of the session.
type carry struct {
	// Work includes schedules whose Stop hook has not run yet.
	carries, sameIdentity, sameRun, switchable, tooLarge bool
}

func (c carry) current(p *process, s app.SessionRef, l launchEnvironment, installed string) bool {
	return c.sameRun && c.sameIdentity && p.identity != "" &&
		p.provider == providerKey(s.Provider) && p.environment == l.digest &&
		p.idleCompact == s.IdleCompact && p.idleThreshold == s.IdleCompactThreshold &&
		p.mcp.key == toolsKey(s.Tools) && p.installed == installed
}

// Only a possible replacement needs a fresh task check. Ask outside the
// lock, and trust the answer only for the process we checked.
func (a *Agent) dispatchEnvironment(s app.SessionRef, installed *string) launchEnvironment {
	l := environmentFor(s)
	a.mu.Lock()
	cur := a.procs[s.ID]
	var check *process
	if cur != nil && !cur.busy && cur.proc != nil && a.tasked != nil {
		c := a.carryOf(cur, s, l)
		if c.holds() || installed != nil && !c.current(cur.proc, s, l, *installed) {
			check = cur.proc
		}
	}
	a.mu.Unlock()
	if check != nil && a.noTasks(s.ID) {
		l.idle = check
	}
	return l
}

// Called under a.mu. A late adoption may still be replaying its work.
func (a *Agent) carryOf(cur *session, s app.SessionRef, launch launchEnvironment) carry {
	p := cur.proc
	p.mu.Lock()
	sameNative := p.native == "" || p.native == s.Native
	sameSkills := slices.Equal(p.skillDirs, s.SkillDirs)
	switchable := p.memory == s.ClaudeAutoMemory && sameSkills && sameNative
	sameRun := switchable && p.model == s.Model && p.effort == s.Effort
	active, grace := p.tasks || p.awake, cur.retire || p.taskGrace
	p.mu.Unlock()
	// An empty task list can precede the turn its completion wakes.
	// Ordinary turns alone do not need the retirement grace period.
	waiting := grace && !settled(cur)
	unknown := a.tasked != nil && launch.idle != p
	return carry{
		carries:      p.alive() && (active || waiting || unknown || waking(cur)),
		tooLarge:     p.exceeds(s.Provider),
		sameIdentity: launch.matches(p, s.Provider),
		sameRun:      sameRun,
		switchable:   switchable,
	}
}

// A model switch can change the capacity without changing the login.
// Older holders recorded the provider limit but not the effective window.
func (p *process) exceeds(provider *app.Provider) bool {
	if provider == nil || provider.ContextWindow <= 0 {
		return false
	}
	window := p.window
	if window == 0 {
		if n, ok := strings.CutPrefix(p.provider, providerRoute(provider)+"/"); ok {
			window, _ = strconv.ParseInt(n, 10, 64)
		}
	}
	if window <= 0 {
		// Without either bound an older process could be using 1M.
		window = defaultNativeWindow
	}
	return window > provider.ContextWindow
}

// holds says whether a turn would be refused for the work c carries.
func (c carry) holds() bool {
	return c.carries && (!c.sameIdentity || !c.switchable || c.tooLarge)
}

// Held says whether a turn of s starting now would be refused for work
// the session's Claude Code, taken on from an earlier Node, carries.
func (a *Agent) Held(_ context.Context, s app.SessionRef) (bool, error) {
	if s.Native == "" {
		// As Turn binds it.
		s.Native = native(s)
	}
	launch := a.dispatchEnvironment(s, nil)
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.procs[s.ID]
	if cur == nil || cur.proc == nil || cur.ending != nil {
		return false, nil
	}
	c := a.carryOf(cur, s, launch)
	if c.holds() && (!c.sameIdentity || c.tooLarge || !cur.retire || waking(cur)) {
		// An old tag may not prove the login. A wakeup or local work
		// may have no retirement notification. Use the queue's bounded
		// retry path in both cases.
		return true, errCarriesWork
	}
	return c.holds(), nil
}
