package bridgewire

import (
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestAnswerRoundTrip(t *testing.T) {
	for _, api := range []*API{anthropic.Messages, responses.Responses} {
		for _, stream := range []bool{false, true} {
			t.Run(api.Name()+map[bool]string{true: "/stream", false: "/whole"}[stream], func(t *testing.T) {
				rec := httptest.NewRecorder()
				req := &neutral.Request{Model: "synthetic", Stream: stream}
				w, err := NewWriter(api, rec, req)
				if err != nil {
					t.Fatal(err)
				}
				events := []*apppb.BridgeEvent{
					{Kind: &apppb.BridgeEvent_Model{Model: "answer-model"}},
					{Kind: &apppb.BridgeEvent_Thinking{Thinking: &apppb.BridgeThinking{Text: "think", Signature: "sig"}}},
					{Kind: &apppb.BridgeEvent_Text{Text: "hello "}}, {Kind: &apppb.BridgeEvent_Text{Text: "world"}},
					{Kind: &apppb.BridgeEvent_Call{Call: &apppb.BridgeToolCall{Id: "call_1", Name: "echo", Arguments: `{"text":"hi"}`}}},
					{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{Input: 11, Output: 7, CacheRead: 3, CacheWrite: 2}}},
					{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL}}},
				}
				for _, e := range events {
					if err = w.Send(e); err != nil {
						t.Fatal(err)
					}
				}
				var resp *neutral.Response
				if stream {
					s := api.ReadStream(rec.Result())
					defer func() { _ = s.Close() }()
					var a neutral.Accumulator
					for s.Next() {
						if err = a.Add(s.Event()); err != nil {
							t.Fatal(err)
						}
					}
					if err = s.Err(); err != nil {
						t.Fatal(err)
					}
					resp, _ = a.Response()
				} else {
					resp, err = api.ReadResponse(rec.Result())
					if err != nil {
						t.Fatal(err)
					}
				}
				if resp.Model != "answer-model" || len(resp.Parts) != 3 || resp.Parts[1].Text != "hello world" || string(resp.Parts[2].ToolCall.Arguments) != `{"text":"hi"}` || resp.StopReason != neutral.StopToolCall {
					t.Fatalf("answer: %+v; wire %s", resp, rec.Body)
				}
				u := resp.Usage
				if u == nil || u.InputTokens != 16 || u.OutputTokens != 7 || u.CacheReadTokens != 3 || u.CacheWriteTokens[""] != 2 {
					t.Fatalf("usage: %+v", u)
				}
				if err = w.Send(events[2]); err == nil {
					t.Fatal("accepted event after stop")
				}
			})
		}
	}
}

func TestErrorsAndCutStreams(t *testing.T) {
	for _, api := range []*API{anthropic.Messages, responses.Responses} {
		t.Run(api.Name(), func(t *testing.T) {
			rec := httptest.NewRecorder()
			w, _ := NewWriter(api, rec, &neutral.Request{Model: "synthetic", Stream: true})
			if err := w.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH, Message: "sign in"}}}); err != nil {
				t.Fatal(err)
			}
			if rec.Code != 401 {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			rec = httptest.NewRecorder()
			w, _ = NewWriter(api, rec, &neutral.Request{Model: "synthetic", Stream: true})
			_ = w.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "partial"}})
			cut := rec.Result()
			s := api.ReadStream(cut)
			for s.Next() {
			}
			if !errors.Is(s.Err(), dialect.ErrTruncated) || !errors.Is(s.Err(), io.ErrUnexpectedEOF) {
				t.Fatalf("cut error: %v", s.Err())
			}
			_ = s.Close()
			_ = w.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, Message: "cancelled"}}})
			if api == responses.Responses && !strings.Contains(rec.Body.String(), `"type":"response.failed"`) {
				t.Fatalf("Responses failure has no terminal event: %s", rec.Body)
			}
			fresh := httptest.NewRecorder()
			fresh.Header().Set("Content-Type", "text/event-stream")
			_, _ = fresh.Write(rec.Body.Bytes())
			s = api.ReadStream(fresh.Result())
			for s.Next() {
			}
			var ne *neutral.Error
			if !errors.As(s.Err(), &ne) || !strings.Contains(ne.Message, "cancelled") {
				t.Fatalf("stream error: %v; %s", s.Err(), rec.Body)
			}
			_ = s.Close()
		})
	}
}

func TestFreeformNamespaceAndLimits(t *testing.T) {
	for _, stream := range []bool{false, true} {
		rec := httptest.NewRecorder()
		tool := neutral.Tool{Name: "tools", Description: "Tools", Tools: []neutral.Tool{{Name: "patch", Freeform: true}}}
		w, _ := NewWriter(responses.Responses, rec, &neutral.Request{Model: "synthetic", Stream: stream, Tools: []neutral.Tool{tool}})
		if err := w.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Call{Call: &apppb.BridgeToolCall{Id: "call_1", Name: "tools__patch", Arguments: `{"input":"synthetic patch"}`}}}); err != nil {
			t.Fatal(err)
		}
		if err := w.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL}}}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(rec.Body.String(), `"namespace":"tools"`) || !strings.Contains(rec.Body.String(), `"name":"patch"`) || !strings.Contains(rec.Body.String(), `"input":"synthetic patch"`) {
			t.Fatalf("namespace call: %s", rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	w, _ := NewWriter(responses.Responses, rec, &neutral.Request{Model: "synthetic"})
	_ = w.Send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: strings.Repeat("x", (16<<20)+1)}})
	if !w.Done() || rec.Code != 500 {
		t.Fatalf("oversize: done=%v code=%d", w.Done(), rec.Code)
	}
}

// The reasoning an engine counts of its output reaches a Responses client;
// an engine that counts none still answers.
func TestUsageReasoning(t *testing.T) {
	for _, reasoning := range []*int64{proto.Int64(20), nil} {
		for _, stream := range []bool{false, true} {
			rec := httptest.NewRecorder()
			w, _ := NewWriter(responses.Responses, rec, &neutral.Request{Model: "synthetic", Stream: stream})
			for _, ev := range []*apppb.BridgeEvent{
				{Kind: &apppb.BridgeEvent_Text{Text: "hi"}},
				{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{Input: 10, Output: 50, Reasoning: reasoning}}},
				{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}},
			} {
				if err := w.Send(ev); err != nil {
					t.Fatal(err)
				}
			}
			if got := strings.Contains(rec.Body.String(), `"reasoning_tokens":20`); got != (reasoning != nil) {
				t.Errorf("reasoning %v, stream %v: %s", reasoning != nil, stream, rec.Body)
			}
		}
	}
}
