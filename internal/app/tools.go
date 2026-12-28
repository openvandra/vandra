package app

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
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

// offer serves the method whose tool is named tool to sessions' agents,
// with run: the catalogue declares the method, its description and that
// sessions may call it; its arguments are its request's JSON form, whose
// schema is made from the request message.
func (a *App) offer(tool string, run toolFunc) {
	a.offerAsking(tool, func(ctx context.Context, session string, _ asker, args json.RawMessage) (string, error) {
		return run(ctx, session, args)
	})
}

// offerAsking is offer for a tool that may ask the user.
func (a *App) offerAsking(tool string, run askingFunc) {
	m, ok := api.Node.ByTool(tool)
	if !ok || !m.Callers.Has(api.BySession) {
		panic("app: tool " + tool + " is not a method sessions may call in api.proto")
	}
	a.toolSchemas[m.Name] = api.Schema(m.Input)
	a.toolFuncs[tool] = func(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error) {
		out, err := run(ctx, session, ask, args)
		return out, asRefusal(err)
	}
}

// offeredTools lists a turn's tools: the methods sessions may call, in the
// order the catalogue declares them, none for a guest's turn, whose agent
// acts for someone outside the Network. session_create names the agents
// as registered now.
func (a *App) offeredTools(tx state.Tx, guest bool) []Tool {
	if guest {
		return nil
	}
	var disabled map[string]bool
	if tx != nil {
		if settings, err := loadMCPSettings(tx); err == nil && len(settings.GetBuiltinDisabledTools()) > 0 {
			disabled = make(map[string]bool, len(settings.GetBuiltinDisabledTools()))
			for _, name := range settings.GetBuiltinDisabledTools() {
				disabled[name] = true
			}
		}
	}
	var tools []Tool
	for _, m := range api.Node.Methods() {
		schema, ok := a.toolSchemas[m.Name]
		if !ok || !m.Callers.Has(api.BySession) {
			continue
		}
		if disabled[m.Tool()] {
			continue
		}
		t := Tool{Name: m.Tool(), Description: m.Description, Schema: schema}
		if m.Name == "session.create" {
			t.Description += a.startToolAgents()
		}
		tools = append(tools, t)
	}
	return tools
}

// maxCalls bounds the tool calls one turn has under way at once.
const maxCalls = 16

func (o *output) Call(ctx context.Context, name string, args json.RawMessage) (string, error) {
	if o.t.pool != nil {
		o.Submitted()
	}
	a := o.a
	if guest := o.t.record.GetGuest(); guest != nil {
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_REFUSED, Share: guest.GetShare(), Session: o.id, Guest: guest, Reason: "node_tool"})
		})
		return "", forbidden()
	}
	run := a.toolFuncs[name]
	if run == nil {
		return "", errors.New(NoTool(name))
	}
	if a.builtinToolDisabled(ctx, name) {
		return "", errors.New("tool " + name + " is disabled")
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
	return run(withTurn(ctx, o.t.record.GetId()), o.id, o.Ask, args)
}
