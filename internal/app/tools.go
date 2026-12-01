package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Tool is a tool the Node offers the agent in its sessions. The agent calls
// it back through Output.Call during a turn.
type Tool struct {
	Name        string
	Description string
	// Schema is the JSON Schema of its arguments, which are an object.
	Schema json.RawMessage
}

// toolFunc runs a tool for session, the one whose turn called it, and
// returns what the model is to read.
type toolFunc func(ctx context.Context, session string, args json.RawMessage) (string, error)

// askingFunc is a toolFunc that may ask the user something, as a request
// of the turn that called it.
type askingFunc func(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error)

type asker func(context.Context, *apppb.Request) (Answer, error)

// offer adds a tool every session's turns get.
func (a *App) offer(t Tool, run toolFunc) {
	a.offerAsking(t, func(ctx context.Context, session string, _ asker, args json.RawMessage) (string, error) {
		return run(ctx, session, args)
	})
}

// offerAsking adds a tool that may ask the user.
func (a *App) offerAsking(t Tool, run askingFunc) {
	a.tools = append(a.tools, t)
	a.toolFuncs[t.Name] = func(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error) {
		out, err := run(ctx, session, ask, args)
		return out, asRefusal(err)
	}
}

// offeredTools lists the tools in the order they were offered, the agents
// session_start names as registered now.
func (a *App) offeredTools() []Tool {
	tools := slices.Clone(a.tools)
	for i, t := range tools {
		if t.Name == "session_start" {
			tools[i].Description = a.startToolDescription()
		}
	}
	return tools
}

// maxCalls bounds the tool calls one turn has under way at once.
const maxCalls = 16

func (o *output) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	o.t.produced.Store(true)
	a := o.a
	if guest := o.t.record.GetGuest(); guest != nil {
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_REFUSED, Share: guest.GetShare(), Session: o.id, Guest: guest, Reason: "node_tool"})
		})
		return "", forbidden()
	}
	run := a.toolFuncs[name]
	if run == nil {
		return "", errors.New("no tool " + name)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(o.t.ctx, cancel)()
	a.mu.Lock()
	if o.t.calls >= maxCalls {
		a.mu.Unlock()
		return "", errors.New("too many tool calls under way")
	}
	// A call may wait long, as for another session's reply: the turn is
	// not silent meanwhile.
	o.t.calls++
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		o.t.calls--
		a.mu.Unlock()
		o.Alive()
	}()
	return run(ctx, o.id, o.Ask, args)
}
