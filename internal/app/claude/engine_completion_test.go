package claude

import (
	"encoding/json"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestEngineWaitsForSDKCompletion(t *testing.T) {
	for _, failed := range []bool{false, true} {
		name := "completed"
		if failed {
			name = "failed"
		}
		t.Run(name, func(t *testing.T) {
			var events []*apppb.BridgeEvent
			a := answering{r: &run{}, blocks: map[int]*callBlock{}, send: func(e *apppb.BridgeEvent) error { events = append(events, e); return nil }}
			for _, raw := range []string{`{"type":"message_start"}`, `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`, `{"type":"message_stop"}`} {
				stop, err := a.event(json.RawMessage(raw))
				if stop != 0 || err != nil {
					t.Fatalf("model stop ended SDK turn: %v, %v", stop, err)
				}
			}
			for _, e := range events {
				if e.GetStop() != nil {
					t.Fatal("success sent before SDK result")
				}
			}
			stop, err := a.frame(frame{Type: "result", Result: "synthetic result", IsError: failed})
			if err != nil {
				t.Fatal(err)
			}
			last := events[len(events)-1]
			if failed {
				if stop != 0 || last.GetError() == nil {
					t.Fatal("SDK failure reported as success")
				}
			} else if stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || last.GetStop() == nil {
				t.Fatal("SDK completion did not end answer")
			}
		})
	}
}

func TestEngineReportsAPIErrorsToRequester(t *testing.T) {
	for _, tc := range []struct {
		result string
		kind   apppb.BridgeErrorKind
	}{
		{`API Error: 400 {"type":"error","error":{"type":"invalid_request_error","message":"synthetic failure"}}`, apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID},
		{`API Error: 400 {"error":{"type":"invalid_request_error","message":"You have reached your specified API usage limits."}}`, apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA},
		{`API Error: 400 {"error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the API."}}`, apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA},
		{"API Error: 400 Invalid token limit", apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID},
		{`API Error: {"error":{"type":"invalid_request_error","message":"Invalid author"}}`, apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID},
		{"API Error: 529 Try again later", apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY},
		{"API Error: 500 Internal error", apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED},
	} {
		var failure *apppb.BridgeError
		a := answering{r: &run{}, send: func(e *apppb.BridgeEvent) error {
			failure = e.GetError()
			return nil
		}}
		if _, err := a.frame(frame{Type: "result", IsError: true, Result: tc.result}); err != nil {
			t.Fatal(err)
		}
		if failure.GetKind() != tc.kind || failure.GetMessage() != tc.result {
			t.Errorf("%q: got %v, want %v with original message", tc.result, failure, tc.kind)
		}
	}
}
