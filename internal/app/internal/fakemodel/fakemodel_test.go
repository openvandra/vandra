package fakemodel_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
)

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	r, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Body.Close() })
	return r
}

type streamEvent struct {
	Type  string
	Index int
	Delta struct {
		Type        string
		Text        string
		Thinking    string
		Signature   string
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	}
	Item json.RawMessage
}

func events(t *testing.T, r *http.Response) []streamEvent {
	t.Helper()
	defer func() { _ = r.Body.Close() }()
	if r.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("HTTP %d: %s", r.StatusCode, body)
	}
	var result []streamEvent
	scanner := bufio.NewScanner(r.Body)
	var name string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			name = strings.TrimPrefix(line, "event: ")
		}
		if strings.HasPrefix(line, "data: ") {
			var event streamEvent
			var wire map[string]json.RawMessage
			data := []byte(strings.TrimPrefix(line, "data: "))
			_ = json.Unmarshal(data, &wire)
			if len(wire["delta"]) > 0 && wire["delta"][0] == '"' {
				delete(wire, "delta")
				data, _ = json.Marshal(wire)
			}
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatal(err)
			}
			if event.Type != name {
				t.Fatalf("event %q has type %q", name, event.Type)
			}
			result = append(result, event)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestAnthropicStreamReassemblesToolInput(t *testing.T) {
	input := map[string]string{"command": "echo ❄", "description": "Echo"}
	fake := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if r.Model != "claude-fake" || r.System != "one\ntwo" || r.LastUserText() != "say hi" || !slices.Equal(r.Tools, []string{"Bash"}) {
			t.Errorf("request: %+v", r)
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("hmm"), fakemodel.Text("hello ❄"), fakemodel.ToolUse("toolu_1", "Bash", input)}}
	})
	stream := events(t, post(t, fake.URL()+"/v1/messages?beta=true", `{"model":"claude-fake","system":[{"type":"text","text":"one"},{"type":"text","text":"two"}],"messages":[{"role":"user","content":"say hi"}],"tools":[{"name":"Bash"}],"stream":true}`))
	var order []string
	var text, thinking, signature, toolJSON, stop string
	for _, event := range stream {
		order = append(order, event.Type)
		text += event.Delta.Text
		thinking += event.Delta.Thinking
		signature += event.Delta.Signature
		toolJSON += event.Delta.PartialJSON
		if event.Delta.StopReason != "" {
			stop = event.Delta.StopReason
		}
	}
	want := []string{"message_start"}
	for _, count := range []int{4, 3, 3} {
		want = append(want, "content_block_start")
		for range count {
			want = append(want, "content_block_delta")
		}
		want = append(want, "content_block_stop")
	}
	want = append(want, "message_delta", "message_stop")
	var got map[string]string
	if err := json.Unmarshal([]byte(toolJSON), &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, want) || !reflect.DeepEqual(got, input) || text != "hello ❄" || thinking != "hmm" || signature != "sig" || stop != "tool_use" {
		t.Fatalf("order %v; tool %v; text %q; thinking %q/%q; stop %q", order, got, text, thinking, signature, stop)
	}
}

func TestRecordingAndBodyLimits(t *testing.T) {
	a := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		// A script may alter its request without altering the recording.
		r.Header.Set("X-Script", "changed")
		return fakemodel.AnthropicReply{Status: http.StatusTooManyRequests, Message: "retry"}
	})
	r := fakemodel.NewResponses(t, func(fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
		return fakemodel.ResponsesReply{Status: http.StatusTooManyRequests, Message: "retry"}
	})
	for _, test := range []struct {
		name, url, path string
		unhandled       func() []string
		models          func() []string
	}{
		{"anthropic", a.URL(), "/v1/messages", a.Unhandled, func() []string {
			var models []string
			for _, req := range a.Requests() {
				models = append(models, req.Model)
			}
			return models
		}},
		{"responses", r.URL(), "/v1/responses", r.Unhandled, func() []string {
			var models []string
			for _, req := range r.Requests() {
				models = append(models, req.Model)
			}
			return models
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for i := range 258 {
				response := post(t, test.url+test.path, fmt.Sprintf(`{"model":"model-%d"}`, i))
				if response.StatusCode != http.StatusTooManyRequests {
					t.Fatalf("scripted error: %d", response.StatusCode)
				}
				_ = response.Body.Close()
				response = post(t, fmt.Sprintf("%s/unknown-%d?beta=true", test.url, i), "")
				if response.StatusCode != http.StatusNotFound || response.Header.Get("Content-Type") != "application/json" {
					t.Fatalf("unknown endpoint: %+v", response)
				}
				_ = response.Body.Close()
			}
			if models := test.models(); len(models) != 256 || models[0] != "model-2" || models[255] != "model-257" {
				t.Fatalf("recorded models: %v", models)
			}
			unknown := test.unhandled()
			if len(unknown) != 256 || unknown[0] != "POST /unknown-2" {
				t.Fatalf("unhandled: %v", unknown)
			}
			unknown[0] = "changed"
			if test.unhandled()[0] != "POST /unknown-2" {
				t.Fatal("Unhandled shares its backing array")
			}
			response := post(t, test.url+test.path, strings.Repeat(" ", (32<<20)+1))
			if response.StatusCode != http.StatusRequestEntityTooLarge || len(test.models()) != 256 {
				t.Fatalf("oversized body: HTTP %d", response.StatusCode)
			}
		})
	}
	copy := a.Requests()
	copy[0].Body[0] = '!'
	copy[0].Header.Set("X-Copy", "changed")
	if got := a.Requests()[0]; got.Body[0] != '{' || got.Header.Get("X-Copy") != "" || got.Header.Get("X-Script") != "" {
		t.Fatal("recording shares mutable request data")
	}
}

func TestResponsesStreamAndFunctionOutputs(t *testing.T) {
	fake := fakemodel.NewResponses(t, func(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
		if r.LastUserText() != "say\nhi" || !slices.Equal(r.Tools, []string{"borrower::shell"}) {
			t.Errorf("request: %+v", r)
		}
		if len(r.FunctionOutputs()) == 0 {
			return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.FunctionCall("call_1", "borrower::shell", map[string]string{"cmd": "echo bridges-smoke"})}}
		}
		if !slices.Equal(r.FunctionOutputs(), []string{"bridges-smoke\nexit 0", "second"}) {
			t.Errorf("outputs: %q", r.FunctionOutputs())
		}
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.Reasoning("hmm"), fakemodel.OutputText("done")}}
	})
	input := `{"type":"function_call_output","output":"old"},{"type":"message","role":"user","content":[{"type":"input_text","text":"say"},{"type":"input_text","text":"hi"}]}`
	request := func(input string) []streamEvent {
		return events(t, post(t, fake.URL()+"/v1/responses?beta=true", `{"model":"fake-model","instructions":"test","tools":[{"type":"namespace","name":"borrower","tools":[{"type":"function","name":"shell"}]}],"stream":true,"input":[`+input+`]} `))
	}
	first := request(strings.Replace(input, `"type":"message",`, "", 1))
	filter := func(es []streamEvent) []streamEvent {
		var out []streamEvent
		for _, e := range es {
			switch e.Type {
			case "response.created", "response.output_item.added", "response.output_item.done", "response.completed":
				out = append(out, e)
			}
		}
		return out
	}
	first = filter(first)
	var call struct {
		ID, Name, Arguments, Namespace string
		CallID                         string `json:"call_id"`
	}
	if len(first) != 4 || first[0].Type != "response.created" || first[1].Type != "response.output_item.added" || first[2].Type != "response.output_item.done" || first[3].Type != "response.completed" {
		t.Fatalf("events: %+v", first)
	}
	if err := json.Unmarshal(first[2].Item, &call); err != nil {
		t.Fatal(err)
	}
	var args map[string]string
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(call.ID, "fc_") || call.CallID != "call_1" || call.Name != "shell" || call.Namespace != "borrower" || args["cmd"] != "echo bridges-smoke" {
		t.Fatalf("call: %+v, args: %v", call, args)
	}
	second := filter(request(input + `,` + string(first[2].Item) + `,{"type":"function_call_output","call_id":"call_1","output":[{"text":"bridges-smoke"},{"text":"exit 0"}]},{"type":"custom_tool_call_output","output":"second"}`))
	var message struct {
		ID      string
		Content []struct{ Text string }
	}
	if len(second) != 6 {
		t.Fatalf("events: %+v", second)
	}
	if err := json.Unmarshal(second[4].Item, &message); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(message.ID, "msg_") || len(message.Content) != 1 || message.Content[0].Text != "done" {
		t.Fatalf("message: %+v", message)
	}
}

func TestResponsesCodeModeTools(t *testing.T) {
	fake := fakemodel.NewResponses(t, func(r fakemodel.ResponsesRequest) fakemodel.ResponsesReply {
		if !slices.Equal(r.Tools, []string{"Bash", "t1_0_mcp__echo"}) {
			t.Errorf("code-mode tools: %v", r.Tools)
		}
		return fakemodel.ResponsesReply{Items: []json.RawMessage{fakemodel.FunctionCall("call_1", "Bash", map[string]string{"command": "echo synthetic"})}}
	})
	events(t, post(t, fake.URL()+"/v1/responses", `{"model":"synthetic","stream":true,"input":[{"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec","description":"declare const tools: { Bash(args: {}): Promise<unknown>; };\ndeclare const tools: { t1_0_mcp__echo(args: {}): Promise<unknown>; };"}]}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"declare const tools: { invented(args: {}): Promise<unknown>; };"}]}]}`))
}
