package codex

import (
	"context"
	"errors"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestEngineLimitsWithoutThreadID(t *testing.T) {
	var seen []*apppb.LimitWindow
	a := answering{r: &run{thread: "thread"}, limits: func(_ context.Context, windows []*apppb.LimitWindow) error {
		seen = windows
		return errors.New("store unavailable")
	}}
	done, _, err := a.message(t.Context(), message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)})
	if done || err != nil || len(seen) != 2 || seen[0].GetUsedFraction() != .4 {
		t.Fatalf("limits %v, done %t, error %v", seen, done, err)
	}
}

func TestEngineLimitsAcrossSuccessfulTurns(t *testing.T) {
	a, s := newServer(t)
	s.thread = "thread"
	c := ctx(t)
	p, err := a.connect(c)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{ctx: c, p: &engineProcess{rpc: p}, thread: s.thread}
	r.msgs, r.unsub = p.subscribe(r.thread, "")
	defer r.unsub()
	for i := range 2 {
		if err := r.give(c, bridgeconv.Input{Message: []bridgeconv.Part{{Text: "bridge limits"}}}); err != nil {
			t.Fatal(err)
		}
		var seen []*apppb.LimitWindow
		_, stop, err := r.answer(c, func(*apppb.BridgeEvent) error { return nil }, func(_ context.Context, windows []*apppb.LimitWindow) error {
			seen = append(seen, windows...)
			return nil
		})
		if err != nil || stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END || len(seen) != 2 || seen[1].GetUsedFraction() != .93 {
			t.Fatalf("turn %d: limits %v, stop %v, error %v", i+1, seen, stop, err)
		}
	}
}
