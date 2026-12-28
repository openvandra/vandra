package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// uiRequest is an extension's request of the client: a dialog, which
// waits for an answer, or a notification.
type uiRequest struct {
	ID          string   `json:"id"`
	Method      string   `json:"method"`
	Title       string   `json:"title"`
	Message     string   `json:"message"`
	Options     []string `json:"options"`
	Placeholder string   `json:"placeholder"`
	StatusKey   string   `json:"statusKey"`
	StatusText  string   `json:"statusText"`
}

func (q uiRequest) dialog() bool {
	switch q.Method {
	case "select", "confirm", "input", "editor":
		return true
	}
	return false
}

// marked is what Vandra's extension asks, in a dialog's title.
type marked struct {
	Token string          `json:"vandra"`
	Kind  string          `json:"kind"`
	Tool  string          `json:"tool"`
	Call  string          `json:"call"`
	Input json.RawMessage `json:"input"`
	Args  json.RawMessage `json:"args"`
}

const (
	allow = "allow"
	deny  = "deny"
)

// answer replies to dialog q: Vandra's extension's requests are the
// user's or the Node's to answer, other extensions' the user's.
func (t *turn) answer(ctx context.Context, q uiRequest) {
	var m marked
	if json.Unmarshal([]byte(q.Title), &m) == nil && m.Token == t.config.Token {
		switch {
		case m.Kind == "permission" && q.Method == "select":
			value := t.permit(ctx, m)
			if !errors.Is(context.Cause(ctx), app.ErrDetached) {
				t.reply(q, value)
			}
			return
		case m.Kind == "call" && q.Method == "editor":
			value := t.run(ctx, m)
			if !errors.Is(context.Cause(ctx), app.ErrDetached) {
				t.reply(q, value)
			}
			return
		}
	}
	ans, err := t.out.Ask(ctx, &apppb.Request{Id: "ui:" + q.ID, Kind: &apppb.Request_Questions{Questions: &apppb.Questions{
		Questions: []*apppb.Question{question(q)},
	}}})
	if errors.Is(context.Cause(ctx), app.ErrDetached) {
		return
	}
	if err != nil || len(ans.Answers) == 0 {
		t.cancel(q)
		return
	}
	a := ans.Answers[0]
	switch q.Method {
	case "confirm":
		t.send(map[string]any{"type": "extension_ui_response", "id": q.ID, "confirmed": len(a.GetChoices()) > 0 && a.GetChoices()[0] == "Yes"})
	case "select":
		if len(a.GetChoices()) == 0 {
			t.cancel(q)
			return
		}
		t.reply(q, a.GetChoices()[0])
	default:
		t.reply(q, a.GetText())
	}
}

// question asks what another extension's dialog does.
func question(q uiRequest) *apppb.Question {
	text := strings.TrimSpace(q.Title + "\n\n" + q.Message)
	switch q.Method {
	case "confirm":
		return &apppb.Question{Id: "answer", Header: "pi", Text: text, Choices: []*apppb.Choice{{Label: "Yes"}, {Label: "No"}}}
	case "select":
		var choices []*apppb.Choice
		for _, o := range q.Options {
			choices = append(choices, &apppb.Choice{Label: o})
		}
		return &apppb.Question{Id: "answer", Header: "pi", Text: text, Choices: choices}
	}
	return &apppb.Question{Id: "answer", Header: "pi", Text: text, Other: true}
}

// permit asks the user whether a tool call may go ahead.
func (t *turn) permit(ctx context.Context, m marked) string {
	ans, err := t.out.Ask(ctx, &apppb.Request{Id: "call:" + m.Call, Call: m.Call, Kind: &apppb.Request_Permission{Permission: &apppb.Permission{
		Tool:   m.Tool,
		Title:  truncate(callTitle(m.Tool, m.Input), maxTitle),
		Input:  truncate(string(m.Input), maxInput),
		Detail: fmt.Sprintf("pi wants to use **%s**.", m.Tool),
		Options: []*apppb.Option{
			{Id: allow, Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
			{Id: deny, Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
		},
	}}})
	if err != nil || ans.Option != allow {
		return deny
	}
	return allow
}

// run runs one of the turn's tools for the extension.
func (t *turn) run(ctx context.Context, m marked) string {
	args := m.Args
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	var (
		text string
		err  error
	)
	if res, cerr, handled := t.mcp.call(ctx, m.Tool, args); handled {
		text, err = res, cerr
	} else {
		text, err = t.out.Call(ctx, m.Tool, args)
	}
	reply := struct {
		OK   bool   `json:"ok"`
		Text string `json:"text"`
	}{err == nil, text}
	if err != nil {
		reply.Text = err.Error()
	}
	b, _ := json.Marshal(reply)
	return string(b)
}

func (t *turn) reply(q uiRequest, value string) {
	t.send(map[string]any{"type": "extension_ui_response", "id": q.ID, "value": value})
}

func (t *turn) cancel(q uiRequest) {
	t.send(map[string]any{"type": "extension_ui_response", "id": q.ID, "cancelled": true})
}

func (t *turn) send(v any) { _ = t.p.send(v) }

// isReady says whether a notification is Vandra's extension saying it
// holds the turn to its level.
func (t *turn) isReady(q uiRequest) bool {
	return q.Method == "setStatus" && q.StatusKey == "vandra" && q.StatusText == t.config.Token+" "+t.config.Level
}
