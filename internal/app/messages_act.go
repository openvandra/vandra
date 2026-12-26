package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	actQuery        = "session.act"
	archiveActQuery = "session.archiveAct"
	// actTimeout bounds asking another Node to act.
	actTimeout = 15 * time.Second
)

// actOn has node start, stop or change one of its sessions for c, as tool
// does here with args, and says the tool's result.
func (a *App) actOn(ctx context.Context, node keywire.NodeID, c starter, tool string, args any) (string, error) {
	if a.Nodes == nil {
		return "", refused("unsupported", "this Node reaches no other")
	}
	b, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	payload, err := proto.Marshal(&apppb.SessionAct{Caller: c.uri, Depth: c.depth, Limit: c.limit, Agent: c.agent, Tool: tool, Args: b, Approved: c.approved})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()
	cl, err := a.Nodes.Client(ctx, node)
	var got []byte
	if err == nil {
		var memory *string
		switch in := args.(type) {
		case startArgs:
			memory = in.ClaudeAutoMemory
		case updateArgs:
			memory = in.ClaudeAutoMemory
		}
		if memory != nil {
			if err := requireClaudeMemory(ctx, cl); err != nil {
				return "", err
			}
		}
		route := actQuery
		if tool == "session_archive" {
			if err := requireArchiveCascade(ctx, cl); err != nil {
				return "", err
			}
			route = archiveActQuery
		}
		got, err = cl.Query(ctx, route, payload)
	}
	var failure *state.Failure
	if errors.As(err, &failure) && failure.Code != "timeout" {
		if failure.Code == "not_found" && failure.Message == "no query named "+archiveActQuery {
			return "", archiveUpgrade()
		}
		return "", &state.Rejection{Code: failure.Code, Message: failure.Message}
	}
	if err != nil {
		return "", fmt.Errorf("the Node %s cannot be reached now: %w", a.nodeName(node), err)
	}
	var out apppb.SessionActed
	if err := proto.Unmarshal(got, &out); err != nil {
		return "", err
	}
	return out.GetResult(), nil
}

// sessionActor answers "session.act" from another Node of the Network,
// for one of that Node's sessions.
type sessionActor struct {
	a     *App
	route string
}

// Both ends must understand explicit cascade and result-carried refusals.
// Never fall back to the old routes, even when cascade is omitted.
func archiveUpgrade() *state.Rejection {
	return &state.Rejection{Code: "upgrade_required", Message: "Upgrade both Nodes to archive across the Network with explicit cascade support."}
}

func (q sessionActor) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	a := q.a
	var m apppb.SessionAct
	if proto.Unmarshal(args, &m) != nil {
		return nil, invalid("malformed act")
	}
	from, err := a.parseIn(m.GetCaller(), uri.KindSession)
	if err != nil {
		return nil, err
	}
	if peer.Role != keywire.RoleOwner || peer.Node == (keywire.NodeID{}) || from.Node != uri.ID(peer.Node) {
		return nil, &state.Rejection{Code: "forbidden", Message: "a Node acts only for its own sessions"}
	}
	if (m.GetTool() == "session_archive") != (q.route == archiveActQuery) {
		return nil, archiveUpgrade()
	}
	c := starter{uri: m.GetCaller(), depth: m.GetDepth(), limit: capLimit(m.GetLimit()), agent: m.GetAgent(), approved: m.GetApproved()}
	var out any
	switch m.GetTool() {
	case "session_create":
		var in startArgs
		if err := json.Unmarshal(m.GetArgs(), &in); err != nil {
			return nil, invalid("arguments: " + err.Error())
		}
		if err := a.withDefaults(ctx, c, &in); err != nil {
			return nil, err
		}
		// A level kept on the starter's Node is not chosen here: it is
		// held to the starter's, as one named would be.
		withKept(&in, cmp.Or(in.Agent, c.agent))
		id, err := a.startSession(ctx, c, in)
		if err != nil {
			return nil, err
		}
		var agent string
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, id)
			agent = s.GetAgent()
			return err
		}); err != nil {
			return nil, err
		}
		out = remoteStart{Session: a.sessionURI(id), Agent: agent}
	case "turn_cancel":
		var in stopArgs
		if err := json.Unmarshal(m.GetArgs(), &in); err != nil {
			return nil, invalid("arguments: " + err.Error())
		}
		id, err := a.ownSession(in.Session)
		if err != nil {
			return nil, err
		}
		was, err := a.stopSession(ctx, c, id)
		if err != nil {
			return nil, err
		}
		out = map[string]string{"previous_status": was}
	case "session_archive":
		var in archiveArgs
		if err := json.Unmarshal(m.GetArgs(), &in); err != nil {
			return nil, invalid("arguments: " + err.Error())
		}
		id, err := a.ownSession(in.Session)
		if err != nil {
			return nil, err
		}
		if out, err = a.archiveSession(ctx, c, id, in.Cascade); err != nil {
			return nil, err
		}
	case "session_unarchive":
		var in stopArgs
		if err := json.Unmarshal(m.GetArgs(), &in); err != nil {
			return nil, invalid("arguments: " + err.Error())
		}
		id, err := a.ownSession(in.Session)
		if err != nil {
			return nil, err
		}
		if err := a.unarchiveSession(ctx, c, id); err != nil {
			return nil, err
		}
		out = map[string]string{"status": "listed"}
	case "session_update":
		var in updateArgs
		if err := json.Unmarshal(m.GetArgs(), &in); err != nil {
			return nil, invalid("arguments: " + err.Error())
		}
		id, err := a.ownSession(in.Session)
		if err != nil {
			return nil, err
		}
		if out, err = a.updateSession(ctx, c, id, in); err != nil {
			return nil, err
		}
	default:
		return nil, invalid(NoTool(m.GetTool()))
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.SessionActed{Result: string(b)})
}

// ownSession is the id of the session of this Node u names.
func (a *App) ownSession(u string) (string, error) {
	p, here, err := a.sessionOn(u)
	if err != nil {
		return "", err
	}
	if !here {
		return "", invalid(u + " is not a session of this Node")
	}
	return p.Session.String(), nil
}
