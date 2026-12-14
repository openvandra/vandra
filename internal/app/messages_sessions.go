package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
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
	_, self := a.self()
	rows, err := a.listOn(ctx, self, "this Node", sessionLister{a}.Query)
	if err != nil {
		return "", err
	}
	if in.Scope != "node" && a.Nodes != nil {
		rows = append(rows, a.listOthers(ctx)...)
	}
	me := a.sessionURI(session)
	out := rows[:0]
	q := strings.ToLower(in.Query)
	for _, r := range rows {
		r.Self = r.URI == me
		if (in.Scope == "" || in.Scope == "project") && r.Project != mine {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(r.Title), q) && !strings.Contains(strings.ToLower(r.Project), q) {
			continue
		}
		out = append(out, r)
	}
	return result(out)
}

// listOthers asks every other Node for its sessions at once; one that
// cannot be reached shows none.
func (a *App) listOthers(ctx context.Context) []listed {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	var mu sync.Mutex
	var all []listed
	var wg sync.WaitGroup
	for _, n := range a.Nodes.Others() {
		wg.Go(func() {
			rows, err := a.listOn(ctx, n.ID, n.Name, func(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
				cl, err := a.Nodes.Client(ctx, n.ID)
				if err != nil {
					return nil, err
				}
				return cl.Query(ctx, listSessionsQuery, args)
			})
			if err != nil {
				return
			}
			mu.Lock()
			all = append(all, rows...)
			mu.Unlock()
		})
	}
	wg.Wait()
	return all
}

func (a *App) listOn(ctx context.Context, node keywire.NodeID, name string, query func(context.Context, keywire.Peer, []byte) ([]byte, error)) ([]listed, error) {
	b, err := query(ctx, keywire.Peer{}, nil)
	if err != nil {
		return nil, err
	}
	var got apppb.ListedSessions
	if err := proto.Unmarshal(b, &got); err != nil {
		return nil, err
	}
	network, _ := a.self()
	rows := make([]listed, 0, len(got.GetSessions()))
	for _, s := range got.GetSessions() {
		id, err := uri.ParseID(s.GetId())
		if err != nil {
			continue
		}
		r := listed{Parent: s.Parent, Depth: s.Depth, URI: uri.URI{Kind: uri.KindSession, Network: uri.Network(network), Node: uri.ID(node), Session: id}.String(),
			Title: s.GetTitle(), Agent: s.GetAgent(), Model: s.GetModel(), ClaudeAutoMemory: s.GetClaudeAutoMemory(), Node: name, State: "idle"}
		if s.Compactions != nil {
			r.Compactions, err = protojson.Marshal(s.Compactions)
			if err != nil {
				return nil, err
			}
		}
		if s.GetCwd() != "" {
			r.Project, r.Cwd = filepath.Base(s.GetCwd()), s.GetCwd()
		}
		if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			r.State = "working"
		}
		r.Ref = sessionRef(r.URI, r.Title, r.Agent, r.Cwd, a.nodeName(node))
		rows = append(rows, r)
	}
	return rows, nil
}
