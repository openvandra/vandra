package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"

	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// listTimeout bounds asking another Node for its sessions.
const listTimeout = 5 * time.Second

// listed is a row of session_list.
type listed struct {
	Parent           string          `json:"parent,omitempty"`
	Depth            uint32          `json:"depth,omitempty"`
	ClaudeAutoMemory string          `json:"claude_auto_memory,omitempty"`
	Compactions      json.RawMessage `json:"compactions,omitempty"`
	URI              string          `json:"uri"`
	Title            string          `json:"title"`
	Project          string          `json:"project,omitempty"`
	Cwd              string          `json:"cwd,omitempty"`
	Agent            string          `json:"agent"`
	Model            string          `json:"model,omitempty"`
	Node             string          `json:"node"`
	State            string          `json:"state"`
	Archived         bool            `json:"archived,omitempty"`
	Self             bool            `json:"self,omitempty"`
	// Ref is how to refer to it in what an agent writes.
	Ref string `json:"ref"`
}

func (a *App) sessionsTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var req apppb.ListSessions
	if err := toolRequest("session_list", args, &req); err != nil {
		return "", err
	}
	in := struct{ Scope, Query string }{req.GetScope(), req.GetQuery()}
	switch in.Scope {
	case "", "project", "node", "network":
	default:
		return "", errors.New(`scope is "project", "node" or "network"`)
	}
	var mine string
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err == nil && !s.GetScratch() {
			mine = filepath.Base(s.GetCwd())
		}
		return err
	}); err != nil {
		return "", err
	}
	network, self := a.self()
	fetch := func(ctx context.Context, node keywire.NodeID, args []byte) ([]byte, error) {
		if node == self {
			return sessionLister{a}.Query(ctx, keywire.Peer{}, args)
		}
		if a.Nodes == nil {
			return nil, errors.New("node unavailable")
		}
		ctx, cancel := context.WithTimeout(ctx, listTimeout)
		defer cancel()
		cl, err := a.Nodes.Client(ctx, node)
		if err != nil {
			return nil, err
		}
		return cl.Query(ctx, listSessionsQuery, args)
	}
	owner := "session:" + session
	archivedFlag := "0"
	if req.GetArchived() {
		archivedFlag = "1"
	}
	filter := sha256.Sum256([]byte(in.Scope + "\x00" + in.Query + "\x00" + archivedFlag))
	saved := sessionCursor{token: owner, filter: filter, archived: req.GetArchived(), includeArchived: req.GetIncludeArchived()}
	if req.GetCursor() != "" {
		var err error
		saved, err = a.mergedLists.resume(req.GetCursor(), owner)
		if err != nil {
			return "", err
		}
		if saved.filter != filter || saved.includeArchived != req.GetIncludeArchived() {
			return "", invalid("session filters changed; start over")
		}
	} else {
		nodes := []keywire.NodeID{self}
		if in.Scope != "node" && a.Nodes != nil {
			for _, n := range a.Nodes.Others() {
				nodes = append(nodes, n.ID)
			}
		}
		var initial []byte
		if req.GetArchived() || req.GetIncludeArchived() {
			var err error
			initial, err = proto.Marshal(&apppb.ListSessions{Archived: req.GetArchived(), IncludeArchived: req.GetIncludeArchived()})
			if err != nil {
				return "", err
			}
		}
		for _, ans := range queryNodes(ctx, nodes, initial, fetch) {
			if ans.err != nil {
				if ans.node == self {
					return "", ans.err
				}
				saved.unreachable = append(saved.unreachable, a.nodeLabel(ans.node))
				continue
			}
			src := sessionSource{node: ans.node}
			if err := src.read(ans.answer); err != nil {
				return "", err
			}
			saved.nodes = append(saved.nodes, src)
		}
	}
	q := strings.ToLower(in.Query)
	keep := func(s *apppb.ListedSession) bool {
		project := ""
		if s.GetCwd() != "" {
			project = filepath.Base(s.GetCwd())
		}
		if (in.Scope == "" || in.Scope == "project") && project != mine {
			return false
		}
		return q == "" || strings.Contains(strings.ToLower(s.GetTitle()), q) || strings.Contains(strings.ToLower(project), q)
	}
	got, err := a.mergeSessions(ctx, saved, req.GetLimit(), fetch, keep)
	if err != nil {
		return "", err
	}
	rows := make([]listed, 0, len(got.GetSessions()))
	for _, s := range got.GetSessions() {
		u, err := uri.Parse(s.GetUri())
		if err != nil {
			continue
		}
		node := keywire.NodeID(u.Node)
		name := a.nodeName(node)
		if node == self {
			name = "this Node"
		}
		id, err := uri.ParseID(s.GetId())
		if err != nil {
			continue
		}
		r := listed{Parent: s.Parent, Depth: s.Depth, URI: uri.URI{Kind: uri.KindSession, Network: uri.Network(network), Node: uri.ID(node), Session: id}.String(),
			Title: s.GetTitle(), Agent: s.GetAgent(), Model: s.GetModel(), ClaudeAutoMemory: s.GetClaudeAutoMemory(), Node: name, State: "idle", Archived: s.GetArchived()}
		if s.Compactions != nil {
			r.Compactions, err = protojson.Marshal(s.Compactions)
			if err != nil {
				return "", err
			}
		}
		if s.GetCwd() != "" {
			r.Project, r.Cwd = filepath.Base(s.GetCwd()), s.GetCwd()
		}
		if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			r.State = "working"
		}
		r.Ref = sessionRef(r.URI, r.Title, r.Agent, r.Cwd, a.nodeName(node))
		r.Self = node == self && s.GetId() == session
		rows = append(rows, r)
	}
	return result(struct {
		Sessions    []listed `json:"sessions"`
		NextCursor  string   `json:"nextCursor,omitempty"`
		Truncated   bool     `json:"truncated,omitempty"`
		Unreachable []string `json:"unreachable,omitempty"`
	}{rows, got.GetNextCursor(), got.GetTruncated(), got.GetUnreachable()})
}
