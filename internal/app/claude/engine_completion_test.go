package claude

import (
	"encoding/json"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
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
