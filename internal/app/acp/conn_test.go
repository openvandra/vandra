package acp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
)

type recorder struct {
	mu      sync.Mutex
	updates []SessionUpdate
	asked   chan RequestPermissionRequest
	answer  func(ctx context.Context) (Outcome, error)
}

func (r *recorder) Update(n SessionNotification) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updates = append(r.updates, n.Update)
}

func (r *recorder) RequestPermission(ctx context.Context, q RequestPermissionRequest) (Outcome, error) {
	if r.asked != nil {
		r.asked <- q
	}
	return r.answer(ctx)
}

func (r *recorder) kinds() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, u := range r.updates {
		out = append(out, u.SessionUpdate)
	}
	return out
}

func connect(t *testing.T, h Handler, o fakeacp.Options) *Conn {
	t.Helper()
	toAgent, fromClient := io.Pipe()
	toClient, fromAgent := io.Pipe()
	go func() {
		_ = fakeacp.Serve(toAgent, fromAgent, o)
		_ = fromAgent.Close()
	}()
	c := NewConn(toClient, fromClient, h)
	t.Cleanup(func() {
		c.Close(nil)
		_ = fromClient.Close()
	})
	return c
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestAPromptsUpdatesComeBeforeItsAnswer(t *testing.T) {
	r := &recorder{}
	c := connect(t, r, fakeacp.Options{})
	init, err := c.Initialize(ctx(t), Implementation{Name: "vandra", Title: "Vandra"})
	if err != nil {
		t.Fatal(err)
	}
	var meta struct{ Client string }
	_ = json.Unmarshal(init.Meta, &meta)
	if meta.Client != "vandra" || !init.AgentCapabilities.LoadSession || !init.AgentCapabilities.CanList() {
		t.Fatalf("initialize %+v", init)
	}
	s, err := c.NewSession(ctx(t), "/w")
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Prompt(ctx(t), PromptRequest{SessionID: s.SessionID, Prompt: []ContentBlock{{Type: "text", Text: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopEndTurn || res.Usage.InputTokens != 100 {
		t.Fatalf("answer %+v", res)
	}
	// The session's commands are announced after session/new answers, so
	// they may land anywhere; only the prompt's own updates are ordered.
	got := strings.Join(slices.DeleteFunc(r.kinds(), func(k string) bool { return k == "available_commands_update" }), ",")
	if !strings.HasSuffix(got, "agent_thought_chunk,agent_message_chunk,agent_message_chunk,usage_update,session_info_update") {
		t.Fatalf("updates %s", got)
	}
}

func TestCancellingAPromptCancelsItsPermissionRequest(t *testing.T) {
	r := &recorder{asked: make(chan RequestPermissionRequest, 1)}
	answered := make(chan error, 1)
	r.answer = func(ctx context.Context) (Outcome, error) {
		<-ctx.Done()
		answered <- ctx.Err()
		return Outcome{OptionID: "allow"}, ctx.Err()
	}
	c := connect(t, r, fakeacp.Options{})
	s, err := c.NewSession(ctx(t), "/w")
	if err != nil {
		t.Fatal(err)
	}
	turn, cancel := context.WithCancel(ctx(t))
	done := make(chan PromptResponse, 1)
	go func() {
		res, err := c.Prompt(turn, PromptRequest{SessionID: s.SessionID, Prompt: []ContentBlock{{Type: "text", Text: "run rm -rf /"}}})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("prompt ended with %v", err)
		}
		done <- res
	}()
	q := <-r.asked
	if q.ToolCall.ToolCallID == "" || len(q.Options) != 2 {
		t.Fatalf("asked %+v", q)
	}
	cancel()
	if err := <-answered; err == nil {
		t.Fatal("the permission request was not cancelled")
	}
	// The agent heard "cancelled", not the option the handler named.
	if res := <-done; res.StopReason != StopCancelled {
		t.Fatalf("stopped %q", res.StopReason)
	}
}

func TestAMalformedOrOversizedMessageEndsTheConnection(t *testing.T) {
	for prompt, want := range map[string]error{"junk": ErrMalformed, "huge": ErrTooLarge} {
		t.Run(prompt, func(t *testing.T) {
			c := connect(t, &recorder{}, fakeacp.Options{})
			s, err := c.NewSession(ctx(t), "/w")
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Prompt(ctx(t), PromptRequest{SessionID: s.SessionID, Prompt: []ContentBlock{{Type: "text", Text: prompt}}})
			if !errors.Is(err, want) || !errors.Is(c.Err(), want) {
				t.Fatalf("prompt %v, connection %v", err, c.Err())
			}
			if _, err := c.NewSession(ctx(t), "/w"); !errors.Is(err, want) {
				t.Fatalf("a later call %v", err)
			}
		})
	}
}
