package app

import (
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const starterType = apppb.SessionEdgeType_SESSION_EDGE_TYPE_STARTED_BY

// A session started for one of another Node's sessions has no parent. Its
// starter is kept apart from the tree, so it never reaches descendants,
// child_limit or the parent import.
func starterKey(id string) string { return "starter/" + id }

// writeStarter records c as the starter of session id when c is a session
// of another Node. A user or token starts with no caller session. c comes from the act's authenticated caller, never from
// the request's arguments.
func (a *App) writeStarter(tx state.Tx, id string, c starter) error {
	if c.uri == "" {
		return nil
	}
	if _, here, err := a.sessionOn(c.uri); err != nil || here {
		return err
	}
	return putMessage(tx, sessionEdges, starterKey(id), &apppb.SessionEdge{
		From: a.sessionURI(id), To: c.uri, Type: starterType, CreatedMs: time.Now().UnixMilli(), CreatedBy: actorOf(tx),
	})
}

// startedRemotely says c, a session of another Node, started s, which is
// still outside any tree. A starter may rename, stop and archive s without
// asking; nothing else, and nothing of the sessions s starts. A row that
// does not read back as such grants nothing.
func (a *App) startedRemotely(tx state.Tx, c starter, s *apppb.Session) bool {
	if _, here, err := a.sessionOn(c.uri); err != nil || here {
		return false
	}
	if parent, err := a.parentOf(tx, s.Id); err != nil || parent != "" {
		return false
	}
	b, ok, err := tx.Get(sessionEdges, starterKey(s.Id))
	if err != nil || !ok {
		return false
	}
	var edge apppb.SessionEdge
	return proto.Unmarshal(b, &edge) == nil && edge.Type == starterType && edge.From == a.sessionURI(s.Id) && edge.To == c.uri
}

// onlyTitle says in changes nothing of a session but its title.
func (in updateArgs) onlyTitle() bool {
	return in.Title != nil && in.Provider == nil && in.Model == nil && in.Effort == nil &&
		in.Permission == nil && in.Parent == nil && in.ClaudeAutoMemory == nil
}
