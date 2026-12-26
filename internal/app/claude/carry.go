package claude

import (
	"context"

	"github.com/openvandra/vandra/internal/app"
)

// carry is how a session's process stands to a turn of the session.
type carry struct {
	// carries says the process, taken on from an earlier Node and not
	// known done with its work, is the session's one until it is: what it
	// carries is not ended, and no other writes beside it.
	carries bool
	// sameEnv says it was started with the turn's environment; sameRun
	// that it runs as the turn would, with its provider whatever was saved
	// to it since; switchable that only its model or effort differs.
	sameEnv, sameRun, switchable bool
}

// carryOf is cur's process as a turn of s with launch would find it; a
// different conversation cannot take the work it carries. Called with
// a.mu held.
func carryOf(cur *session, s app.SessionRef, launch launchEnvironment) carry {
	p := cur.proc
	p.mu.Lock()
	sameNative := p.native == "" || p.native == s.Native
	p.mu.Unlock()
	key := providerKey(s.Provider)
	sameProvider := providerOf(p.provider) == providerOf(key)
	return carry{
		carries:    cur.retire && p.alive() && !settled(cur),
		sameEnv:    launch.err == nil && p.environment == launch.digest,
		sameRun:    p.model == s.Model && p.effort == s.Effort && p.memory == s.ClaudeAutoMemory && sameProvider && sameNative,
		switchable: p.memory == s.ClaudeAutoMemory && sameProvider && sameNative,
	}
}

// holds says whether a turn would be refused for the work c carries.
func (c carry) holds() bool {
	return c.carries && (!c.sameEnv || !c.sameRun && !c.switchable)
}

// Held says whether a turn of s starting now would be refused for work
// the session's Claude Code, taken on from an earlier Node, carries.
func (a *Agent) Held(_ context.Context, s app.SessionRef) (bool, error) {
	if s.Native == "" {
		// As Turn binds it.
		s.Native = native(s)
	}
	launch := environmentFor(s.Provider)
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.procs[s.ID]
	if cur == nil || cur.proc == nil || cur.ending != nil {
		return false, nil
	}
	return carryOf(cur, s, launch).holds(), nil
}
