package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

var echoTools = []app.Tool{{Name: "echo", Description: "Echo text", Schema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`)}}

func TestThreadOffersDynamicToolsOnlyOnStart(t *testing.T) {
	a, s := newServer(t)
	ref := session
	ref.Tools = echoTools
	r := &recorder{}
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hi"}, r); err != nil {
		t.Fatal(err)
	}
	ref.Native = r.bound[0]
	a.Close()
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	ref.Native = ""
	ref.ForkFrom = "thr-1"
	if err := a.Turn(ctx(t), ref, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "hi"}, &recorder{}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	got, _ := json.Marshal(s.threads[0]["dynamicTools"])
	want := `[{"description":"Tools offered by Vandra","name":"vandra","tools":[{"description":"Echo text","inputSchema":{"properties":{"text":{"type":"string"}},"required":["text"],"type":"object"},"name":"echo","type":"function"}],"type":"namespace"}]`
	if string(got) != want {
		t.Fatalf("dynamicTools %s", got)
	}
	for _, params := range s.threads[1:] {
		if _, ok := params["dynamicTools"]; ok {
			t.Fatalf("unexpected dynamicTools: %v", params)
		}
	}
}

func TestDynamicToolCall(t *testing.T) {
	for _, tc := range []struct {
		name, prompt, text string
		err                error
		calls              int
		success            bool
	}{
		{name: "success", prompt: "tool", text: "echo: hi", calls: 1, success: true},
		{name: "error", prompt: "tool", text: "Error: unavailable", err: errors.New("unavailable"), calls: 1},
		{name: "namespace", prompt: "tool-other", text: "Error: no tool echo"},
		{name: "decode", prompt: "tool-bad", text: "Error: json: cannot unmarshal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s := newServer(t)
			r := &recorder{call: func(context.Context, string, json.RawMessage) (string, error) { return "echo: hi", tc.err }}
			ref := session
			ref.Tools = echoTools
			if err := a.Turn(ctx(t), ref, app.Prompt{Text: tc.prompt}, r); err != nil {
				t.Fatal(err)
			}
			if len(r.calls) != tc.calls {
				t.Fatalf("calls %v", r.calls)
			}
			if tc.calls > 0 && (r.calls[0].tool != "echo" || string(r.calls[0].args) != `{"text":"hi"}`) {
				t.Fatalf("call %v", r.calls[0])
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			var reply struct {
				Content []toolContent `json:"contentItems"`
				Success bool          `json:"success"`
			}
			if len(s.answers) != 1 {
				t.Fatalf("answers %v", s.answers)
			}
			if err := json.Unmarshal([]byte(s.answers[0]), &reply); err != nil || reply.Success != tc.success || len(reply.Content) != 1 || !strings.HasPrefix(reply.Content[0].Text, tc.text) {
				t.Fatalf("answer %s, %v", s.answers[0], err)
			}
			live := strings.Join(r.live, "\n")
			for _, want := range []string{`call:tool-turn-1:mcp__vandra__echo:TOOL_KIND_UNSPECIFIED:echo:{"text":"hi"}`, "result:tool-turn-1:", tc.text} {
				if !strings.Contains(live, want) {
					t.Fatalf("live lacks %q:\n%s", want, live)
				}
			}
		})
	}
}

func TestDynamicToolInterruptCancelsCall(t *testing.T) {
	a, s := newServer(t)
	entered, cancelled := make(chan struct{}), make(chan struct{})
	r := &recorder{call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
		close(entered)
		<-ctx.Done()
		close(cancelled)
		return "", ctx.Err()
	}}
	c, cancel := context.WithCancel(ctx(t))
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- a.Turn(c, session, app.Prompt{Text: "tool-hang"}, r) }()
	select {
	case <-entered:
	case <-c.Done():
		t.Fatal("call never entered")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("turn: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("turn did not end")
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("call context was not cancelled")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.answers) != 0 {
		t.Fatalf("cancelled call answered: %v", s.answers)
	}
}

func TestDynamicToolResentCallRunsOnce(t *testing.T) {
	a, s := newServer(t)
	release := make(chan struct{})
	r := &recorder{call: func(ctx context.Context, _ string, _ json.RawMessage) (string, error) {
		select {
		case <-release:
			return "echo: hi", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}}
	r.onLive = func() {
		n := 0
		for _, l := range r.live {
			if strings.Contains(l, "=call:") {
				n++
			}
		}
		if n == 2 {
			close(release)
		}
	}
	if err := a.Turn(ctx(t), session, app.Prompt{Text: "tool-twice"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls %v", r.calls)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.answers) != 2 || s.answers[0] != s.answers[1] || !strings.Contains(s.answers[0], "echo: hi") {
		t.Fatalf("answers %v", s.answers)
	}
}
