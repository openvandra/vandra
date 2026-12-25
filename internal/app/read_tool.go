package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/refs"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const readTimeout = 10 * time.Second

func (a *App) readTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.ReadSession
	if err := toolRequest("session_read", args, &q); err != nil {
		return "", err
	}
	in := struct{ Session string }{q.GetId()}
	p, err := a.parseIn(in.Session, uri.KindSession)
	if err != nil {
		return "", readRefusal(err)
	}
	if p.String() == a.sessionURI(session) {
		return "", refused("self", "this is your own conversation")
	}
	if q.GetLimit() > maxReadLimit {
		return "", refused("invalid", "limit must be between 1 and 200")
	}
	req := &apppb.ReadSession{Id: p.Session.String(), Before: q.GetBefore(), Limit: q.GetLimit()}
	b, err := proto.Marshal(req)
	if err != nil {
		return "", err
	}
	name := "this Node"
	if a.local(p) {
		b, err = (sessionReader{a}).Query(ctx, keywire.Peer{}, b)
	} else {
		node := keywire.NodeID(p.Node)
		name = a.nodeName(node)
		ctx, cancel := context.WithTimeout(ctx, readTimeout)
		defer cancel()
		if a.Nodes == nil {
			return "", refused("unavailable", "this Node cannot reach other Nodes")
		}
		var cl *state.Client
		cl, err = a.Nodes.Client(ctx, node)
		if err == nil {
			b, err = cl.Query(ctx, readSessionQuery, b)
		}
		var failure *state.Failure
		if errors.As(err, &failure) && failure.Code != "timeout" {
			return "", refused(failure.Code, failure.Message)
		}
		if err != nil {
			return "", fmt.Errorf("the Node of %s cannot be reached now: %w", in.Session, err)
		}
	}
	if err != nil {
		return "", readRefusal(err)
	}
	var got apppb.SessionRead
	if err := proto.Unmarshal(b, &got); err != nil {
		return "", err
	}
	type turn struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	out := struct {
		URI     string `json:"uri"`
		Title   string `json:"title"`
		Project string `json:"project"`
		Agent   string `json:"agent"`
		Node    string `json:"node"`
		Ref     string `json:"ref"`
		Turns   []turn `json:"turns"`
		Before  string `json:"before,omitempty"`
	}{URI: in.Session, Title: got.GetSession().GetTitle(), Project: got.GetSession().GetProject(), Agent: got.GetSession().GetAgent(), Node: name, Turns: []turn{}}
	out.Ref = refs.Format(refs.Ref, map[string]string{"uri": in.Session, "title": out.Title, "agent": out.Agent, "project": out.Project, "node": a.nodeName(keywire.NodeID(p.Node))})
	for _, t := range got.GetTurns() {
		out.Turns = append(out.Turns, turn{t.GetRole(), t.GetText()})
	}
	out.Before = got.GetBefore()
	return result(out)
}

func readRefusal(err error) error {
	var rej *state.Rejection
	if errors.As(err, &rej) {
		return refused(rej.Code, rej.Message)
	}
	return err
}
