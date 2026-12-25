package claude

import (
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

// A run goes on as a requester's tools grow, but only then: a tool that
// changed or went, or other settings, start a run that answers as asked.
func TestEngineRunGoesOnOnlyAsItsToolsGrow(t *testing.T) {
	echo := &apppb.BridgeTool{Name: "echo", Schema: `{"type":"object"}`}
	monitor := &apppb.BridgeTool{Name: "Monitor", Schema: `{"type":"object"}`}
	started := &apppb.BridgeTurn{System: "s", Model: "m", Tools: []*apppb.BridgeTool{echo, monitor}}
	r := &run{}
	r.offers(started)
	for name, c := range map[string]struct {
		turn *apppb.BridgeTurn
		goes bool
	}{
		"the same tools": {started, true},
		"a tool added":   {&apppb.BridgeTurn{System: "s", Model: "m", Tools: []*apppb.BridgeTool{echo, {Name: "Cron"}, monitor}}, true},
		"a tool changed": {&apppb.BridgeTurn{System: "s", Model: "m", Tools: []*apppb.BridgeTool{{Name: "echo", Schema: `{"type":"object","x":1}`}, monitor}}, false},
		"a tool gone":    {&apppb.BridgeTurn{System: "s", Model: "m", Tools: []*apppb.BridgeTool{echo}}, false},
		"another system": {&apppb.BridgeTurn{System: "other", Model: "m", Tools: started.Tools}, false},
		"another model":  {&apppb.BridgeTurn{System: "s", Model: "other", Tools: started.Tools}, false},
	} {
		if got := r.grown(c.turn, baseSettings(c.turn)); got != c.goes {
			t.Errorf("%s: goes on %v", name, got)
		}
	}
}
