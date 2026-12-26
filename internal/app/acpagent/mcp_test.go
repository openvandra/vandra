package acpagent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
	"github.com/openvandra/vandra/internal/apppb"
)

type toolOutput struct {
	output
	called int
}

func (o *toolOutput) Call(_ context.Context, name string, args json.RawMessage) (string, error) {
	if name != "echo" || string(args) != `{"value":"synthetic"}` {
		return "unexpected call", nil
	}
	o.called++
	return "synthetic result", nil
}

func TestMCPAgentToolsFollowTheTurn(t *testing.T) {
	a := fake(t, fakeacp.Options{})
	ref := app.SessionRef{Cwd: t.TempDir(), Tools: []app.Tool{{Name: "echo", Description: "Synthetic echo", Schema: json.RawMessage(`{"type":"object"}`)}}}
	out := &toolOutput{}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "mcp echo"}, out); err != nil {
		t.Fatal(err)
	}
	if out.called != 1 {
		t.Fatalf("calls: %d", out.called)
	}
	b, _ := json.Marshal(out.live)
	if !strings.Contains(string(b), "synthetic result") {
		t.Fatalf("tool result: %s", b)
	}
	ref.Native = out.bound
	ref.Tools = []app.Tool{{Name: "second"}}
	next := &toolOutput{}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "mcp list"}, next); err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(next.live)
	if !strings.Contains(string(b), "second") || strings.Contains(string(b), "Synthetic echo") {
		t.Fatalf("tools: %s", b)
	}
	m := a.cur.Load().open.get(ref.Native).mcp
	if _, err := m.call(ctx(t), json.RawMessage(`{"name":"second"}`)); err == nil {
		t.Fatal("idle session accepted a call")
	}
}

// Only a call to a tool the Node offered the turn, on its own server, goes
// on without asking the person, in the shape older and newer agy ask in.
func TestMCPOnlyOfferedNodeToolsGoUnasked(t *testing.T) {
	out := &output{asked: make(chan *apppb.Request, 8), answer: func(*apppb.Request) app.Answer { return app.Answer{Option: "deny"} }}
	r := newRecorder(&Agent{}, io.Discard, out)
	r.offered = []app.Tool{{Name: "echo"}}
	r.prompt("s")
	asked := 0
	for _, c := range []struct{ kind, title, input, want string }{
		{"other", "Run mcp_vandra_echo", ``, "allow"},
		{"execute", "MCP Tool echo", `{"ServerName":"vandra","ToolName":"echo","Arguments":{}}`, "allow"},
		{"other", "Run mcp_vandra_delete", ``, "deny"},
		{"other", "Run mcp_other_echo", ``, "deny"},
		{"execute", "Run mcp_vandra_echo", ``, "deny"},
		{"execute", "MCP Tool echo", `{"ServerName":"other","ToolName":"echo","Arguments":{}}`, "deny"},
		{"execute", "MCP Tool delete", `{"ServerName":"vandra","ToolName":"delete","Arguments":{}}`, "deny"},
		{"execute", "Run a command", `{"ServerName":"vandra","ToolName":"echo","CommandLine":"rm -rf /"}`, "deny"},
		{"other", "MCP Tool echo", `{"ServerName":"vandra","ToolName":"echo","Arguments":{}}`, "deny"},
	} {
		o, err := r.permit(ctx(t), acp.RequestPermissionRequest{ToolCall: acp.SessionUpdate{ToolCallID: "c", Kind: &c.kind, Title: &c.title, RawInput: json.RawMessage(c.input)},
			Options: []acp.PermissionOption{{OptionID: "allow", Kind: acp.AllowOnce}, {OptionID: "deny", Kind: acp.RejectOnce}}})
		if c.want == "deny" {
			asked++
		}
		if err != nil || o.OptionID != c.want || len(out.asked) != asked {
			t.Fatalf("%+v: %q, asked %d, %v", c, o.OptionID, len(out.asked), err)
		}
	}
}

func TestMCPSessionsAndCancellation(t *testing.T) {
	first, err := newMCP([]app.Tool{{Name: "echo"}})
	if err != nil {
		t.Fatal(err)
	}
	defer first.close()
	second, err := newMCP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer second.close()
	out := &toolOutput{}
	end := first.serve(ctx(t), []app.Tool{{Name: "echo"}}, out)
	defer end()
	if _, err := second.call(ctx(t), json.RawMessage(`{"name":"echo","arguments":{}}`)); err == nil {
		t.Fatal("another session accepted a call")
	}
	if _, err := first.call(ctx(t), json.RawMessage(`{"name":"echo","arguments":[]}`)); err == nil {
		t.Fatal("array arguments accepted")
	}
}

type cancellingOutput struct {
	output
	entered chan struct{}
}

func (o *cancellingOutput) Call(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
	close(o.entered)
	<-ctx.Done()
	return "", ctx.Err()
}

func TestMCPTurnEndCancelsCallsAndRejectsForeignBearer(t *testing.T) {
	m, err := newMCP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	other, err := newMCP(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.close()
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+other.token)
	w := httptest.NewRecorder()
	m.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("foreign bearer status %d", w.Code)
	}
	out := &cancellingOutput{entered: make(chan struct{})}
	end := m.serve(ctx(t), []app.Tool{{Name: "wait"}}, out)
	done := make(chan error, 1)
	go func() { _, err := m.call(ctx(t), json.RawMessage(`{"name":"wait"}`)); done <- err }()
	<-out.entered
	end()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := m.call(ctx(t), json.RawMessage(`{"name":"wait"}`)); err == nil {
		t.Fatal("call accepted after turn end")
	}
}
