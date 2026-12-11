package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) followTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.FollowSession
	if err := toolRequest("session_follow", args, &q); err != nil {
		return "", err
	}
	in := struct {
		Session, Cursor string
		Wait            int
	}{q.GetId(), q.GetCursor(), int(q.GetWait())}
	p, err := a.parseIn(in.Session, uri.KindSession)
	if err != nil {
		return "", readRefusal(err)
	}
	if p.String() == a.sessionURI(session) {
		return "", refused("self", "this is your own conversation")
	}
	if in.Wait > 60 {
		return "", refused("invalid", "wait must be between 0 and 60")
	}
	req := &apppb.FollowSession{Id: p.Session.String(), Cursor: in.Cursor, Wait: uint32(in.Wait), Until: q.GetUntil()}
	if q.GetUntil() != "" && in.Wait == 0 {
		in.Wait = int(maxFollowWait / time.Second)
	}
	b, err := proto.Marshal(req)
	if err != nil {
		return "", err
	}
	name := "this Node"
	if a.local(p) {
		b, err = a.followSession(ctx, keywire.Peer{}, b)
	} else {
		node := keywire.NodeID(p.Node)
		name = a.nodeName(node)
		ctx, cancel := context.WithTimeout(ctx, time.Duration(in.Wait)*time.Second+readTimeout)
		defer cancel()
		if a.Nodes == nil {
			return "", refused("unavailable", "this Node cannot reach other Nodes")
		}
		var cl *state.Client
		cl, err = a.Nodes.Client(ctx, node)
		if err == nil {
			b, err = cl.CommandResult(ctx, [16]byte(uri.NewID()), followSessionCommand, b)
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
	var got apppb.SessionFollowed
	if err := proto.Unmarshal(b, &got); err != nil {
		return "", err
	}
	type turn struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	turns := func(ts []*apppb.ReadTurn) []turn {
		out := []turn{}
		for _, t := range ts {
			out = append(out, turn{t.GetRole(), t.GetText()})
		}
		return out
	}
	return result(struct {
		URI         string `json:"uri"`
		Title       string `json:"title"`
		Agent       string `json:"agent"`
		Node        string `json:"node"`
		Running     bool   `json:"running"`
		Turns       []turn `json:"turns"`
		Live        []turn `json:"live"`
		LiveFull    bool   `json:"live_unavailable,omitempty"`
		More        bool   `json:"more,omitempty"`
		StartedOver bool   `json:"started_over,omitempty"`
		Cursor      string `json:"cursor"`
	}{
		URI: in.Session, Title: got.GetSession().GetTitle(), Agent: got.GetSession().GetAgent(), Node: name,
		Running: got.GetRunning(), Turns: turns(got.GetTurns()), Live: turns(got.GetLive()), LiveFull: got.GetLiveFull(),
		More: got.GetMore(), StartedOver: got.GetStartedOver(), Cursor: got.GetCursor(),
	})
}
