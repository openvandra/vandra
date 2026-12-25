package app

import (
	"errors"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	sessionEdges = "session-edges"
	edgeState    = "session-edge-state"
	parentType   = apppb.SessionEdgeType_SESSION_EDGE_TYPE_PARENT
)

var errInvalidParent = errors.New("invalid parent edge")

// Parent edges are single-valued by source. Their inverse is the child index.
func parentKey(id string) string { return "parent/" + id }

func (a *App) parentOf(tx state.Tx, id string) (string, error) {
	b, ok, err := tx.Get(sessionEdges, parentKey(id))
	if err != nil || !ok {
		return "", err
	}
	var edge apppb.SessionEdge
	if proto.Unmarshal(b, &edge) != nil || edge.Type != parentType || edge.From != a.sessionURI(id) || edge.To == "" {
		return "", errInvalidParent
	}
	return edge.To, nil
}

func (a *App) writeParent(tx state.Tx, id, parent string) error {
	if parent == "" {
		return tx.Delete(sessionEdges, parentKey(id))
	}
	// A session with a local parent is under that tree, and its starter's right
	// does not come back when it leaves it. The same transaction keeps the right
	// if the move fails.
	if err := tx.Delete(sessionEdges, starterKey(id)); err != nil {
		return err
	}
	return putMessage(tx, sessionEdges, parentKey(id), &apppb.SessionEdge{
		From: a.sessionURI(id), To: parent, Type: parentType, CreatedMs: time.Now().UnixMilli(), CreatedBy: actorOf(tx),
	})
}
