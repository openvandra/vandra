package app

import (
	"errors"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	sessionEdges = "session-edges"
	edgeState    = "session-edge-state"
	parentType   = apppb.SessionEdgeType_SESSION_EDGE_TYPE_PARENT
)

// Parent edges are single-valued by source. Their inverse is the child index.
func parentKey(id string) string { return "parent/" + id }

func (a *App) parentOf(tx state.Tx, id string) (string, error) {
	b, ok, err := tx.Get(sessionEdges, parentKey(id))
	if err != nil || !ok {
		return "", err
	}
	var edge apppb.SessionEdge
	if err := proto.Unmarshal(b, &edge); err != nil {
		return "", err
	}
	if edge.Type != parentType || edge.From != a.sessionURI(id) || edge.To == "" {
		return "", errors.New("invalid parent edge")
	}
	return edge.To, nil
}

func (a *App) writeParent(tx state.Tx, id, parent string) error {
	if parent == "" {
		return tx.Delete(sessionEdges, parentKey(id))
	}
	return putMessage(tx, sessionEdges, parentKey(id), &apppb.SessionEdge{
		From: a.sessionURI(id), To: parent, Type: parentType, CreatedMs: time.Now().UnixMilli(), CreatedBy: actorOf(tx),
	})
}
