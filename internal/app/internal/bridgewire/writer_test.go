package bridgewire

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
	"github.com/openvandra/vandra/internal/apppb"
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
				resp, err := read(api, rec, stream)
				if err != nil {
					t.Fatal(err)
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

// The requester learns how long the engine's cache writes are kept where
// the engine says, and is not told a split of zeros where it does not.
func TestCacheWritesKeepTheirLifetimes(t *testing.T) {
	split := &apppb.BridgeUsage{Input: 1, Output: 1, CacheWrite: 30, CacheWrite_5M: proto.Int64(10), CacheWrite_1H: proto.Int64(20)}
	unsplit := &apppb.BridgeUsage{Input: 1, Output: 1, CacheWrite: 30}
	for _, tc := range []struct {
		name string
		u    *apppb.BridgeUsage
		want map[string]int
	}{
		{"split", split, map[string]int{"5m": 10, "1h": 20}},
		{"unsplit", unsplit, map[string]int{"": 30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w, err := NewWriter(anthropic.Messages, rec, &neutral.Request{Model: "synthetic"})
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range []*apppb.BridgeEvent{
				{Kind: &apppb.BridgeEvent_Text{Text: "hi"}},
				{Kind: &apppb.BridgeEvent_Usage{Usage: tc.u}},
				{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}},
			} {
				if err := w.Send(e); err != nil {
					t.Fatal(err)
				}
			}
			body := rec.Body.String()
			resp, err := anthropic.Messages.ReadResponse(rec.Result())
			if err != nil {
				t.Fatal(err)
			}
			got := resp.Usage.CacheWriteTokens
			if len(got) != len(tc.want) {
				t.Fatalf("cache writes %v, want %v; wire %s", got, tc.want, body)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("cache writes %v, want %v; wire %s", got, tc.want, body)
				}
			}
			if tc.u.CacheWrite_5M == nil && strings.Contains(body, "ephemeral_") {
				t.Fatalf("an unsplit write is told as a split: %s", body)
			}
		})
	}
}

// A usage count the requester's API cannot carry does not cost an answer its
// end: without it the requester takes the answer as cut off and asks again.
func TestSplitCacheWritesDoNotCutTheAnswer(t *testing.T) {
	for _, api := range []*API{anthropic.Messages, responses.Responses} {
		for _, stream := range []bool{false, true} {
			for _, u := range []*apppb.BridgeUsage{
				{Input: 1, Output: 1, CacheWrite: 30, CacheWrite_5M: proto.Int64(10), CacheWrite_1H: proto.Int64(20)},
				{Input: 1, Output: 1, CacheWrite_5M: proto.Int64(0), CacheWrite_1H: proto.Int64(0)},
			} {
				rec := httptest.NewRecorder()
				w, err := NewWriter(api, rec, &neutral.Request{Model: "synthetic", Stream: stream})
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range []*apppb.BridgeEvent{
					{Kind: &apppb.BridgeEvent_Text{Text: "hi"}},
					{Kind: &apppb.BridgeEvent_Usage{Usage: u}},
					{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}},
				} {
					if err := w.Send(e); err != nil {
						t.Fatalf("%s, stream %v: %v", api.Name(), stream, err)
					}
				}
				if rec.Code != http.StatusOK {
					t.Fatalf("%s, stream %v: status %d: %s", api.Name(), stream, rec.Code, rec.Body)
				}
				resp, err := read(api, rec, stream)
				if err != nil {
					t.Fatalf("%s, stream %v: %v; wire %s", api.Name(), stream, err, rec.Body)
				}
				if len(resp.Parts) != 1 || resp.Parts[0].Text != "hi" || resp.StopReason != neutral.StopEnd {
					t.Fatalf("%s, stream %v: answer %+v; wire %s", api.Name(), stream, resp, rec.Body)
				}
				written := 0
				for _, n := range resp.Usage.CacheWriteTokens {
					written += n
				}
				if want := int(u.GetCacheWrite()); written != want || resp.Usage.InputTokens != want+1 || resp.Usage.OutputTokens != 1 {
					t.Fatalf("%s, stream %v: usage %+v; wire %s", api.Name(), stream, resp.Usage, rec.Body)
				}
			}
		}
	}
}

// read is the whole answer a requester reads from rec.
func read(api *API, rec *httptest.ResponseRecorder, stream bool) (*neutral.Response, error) {
	if !stream {
		return api.ReadResponse(rec.Result())
	}
	s := api.ReadStream(rec.Result())
	defer func() { _ = s.Close() }()
	var a neutral.Accumulator
	for s.Next() {
		if err := a.Add(s.Event()); err != nil {
			return nil, err
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	resp, _ := a.Response()
	return resp, nil
}
