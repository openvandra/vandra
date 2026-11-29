package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/refs"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

const readTimeout = 10 * time.Second

func (a *App) readTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var in struct {
		Session, Before string
		Limit           *int
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", errors.New("arguments: " + err.Error())
	}
	p, err := a.parseIn(in.Session, uri.KindSession)
	if err != nil {
		return "", readRefusal(err)
	}
	if p.String() == a.sessionURI(session) {
		return "", refused("self", "this is your own conversation")
	}
	req := &apppb.ReadSession{Id: p.Session.String()}
	if in.Limit != nil {
		if *in.Limit < 1 || *in.Limit > maxReadLimit {
			return "", refused("invalid", "limit must be between 1 and 200")
		}
		req.Limit = uint32(*in.Limit)
	}
	if in.Before != "" {
		epoch, offset, ok := strings.Cut(in.Before, ".")
		req.Epoch, err = base64.RawURLEncoding.DecodeString(epoch)
		before, parseErr := strconv.ParseUint(offset, 10, 64)
		if !ok || err != nil || len(req.Epoch) == 0 || parseErr != nil || strconv.FormatUint(before, 10) != offset {
			return "", refused("invalid", "before is not a cursor from read")
		}
		req.Before = before
	}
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
	if got.GetStart() > 0 {
		out.Before = base64.RawURLEncoding.EncodeToString(got.GetEpoch()) + "." + strconv.FormatUint(got.GetStart(), 10)
	}
	return result(out)
}

func readRefusal(err error) error {
	var rej *state.Rejection
	if errors.As(err, &rej) {
		return refused(rej.Code, rej.Message)
	}
	return err
}
