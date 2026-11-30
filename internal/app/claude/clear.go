package claude

import "regexp"

// sessionID matches the ids Claude Code gives sessions.
var sessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// follow binds the session to the one Claude Code moved to by itself, as
// /clear does: it carries on in a new session with a file of its own, which
// is then the session's transcript and what a restart resumes.
func (t *turn) follow(f frame) error {
	if f.SessionID == "" || f.SessionID == t.native || !sessionID.MatchString(f.SessionID) {
		return nil
	}
	if err := t.out.Bind(f.SessionID); err != nil {
		return err
	}
	t.native = f.SessionID
	t.p.mu.Lock()
	t.p.native = f.SessionID
	t.p.mu.Unlock()
	t.p.keep()
	return nil
}
