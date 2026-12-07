package app

import (
	"context"
	"errors"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/recordstore"
	"github.com/Bowl42/vandra/internal/apppb"
)

// recordExitEngine keeps a record with its caller, and says what it is
// given back of it.
type recordExitEngine struct{ *caller }

func (e *recordExitEngine) Serve(ctx context.Context, by BridgeCaller, _ *Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if by.Records == nil {
		return errors.New("no records kept")
	}
	heads, err := by.Records.Recall(ctx, &apppb.BridgeRecall{})
	if err != nil {
		return err
	}
	said := "kept"
	if h := heads.GetRecords(); len(h) == 0 {
		line := []byte("synthetic record line\n")
		rec := &apppb.BridgeRecord{Session: "engine-session", Data: line, Size: int64(len(line)), State: []byte("synthetic state")}
		if err := by.Records.Keep(ctx, rec); err != nil {
			return err
		}
	} else {
		got, err := by.Records.Recall(ctx, &apppb.BridgeRecall{Session: h[0].GetSession()})
		if err != nil {
			return err
		}
		said = "given back " + string(h[0].GetState()) + ": " + string(got.GetRecords()[0].GetData())
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: said}}); err != nil {
		return err
	}
	return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}})
}

// A borrower keeps the record an Exit's engine gives it, over the bridge
// channel, and gives it back when the engine asks.
func TestExitEngineRecordsAreKeptByTheBorrowerAndGivenBack(t *testing.T) {
	f := exitHost(t)
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic record engine", Agent: &recordExitEngine{f.app.agent("gate").(*caller)}}, "")
	records := (&recordstore.Store{Root: t.TempDir()}).For("session", "gate", "conversation")
	kp, share, _ := f.redeem(t)
	cl := f.client(t, kp, share)
	turn := func() string {
		text := ""
		err := exchangeBridge(f.ctx, cl, &apppb.EngineOpen{Agent: "gate", Session: "opaque-session"}, callerAnswers{records: records},
			&apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}},
			func(e *apppb.BridgeEvent) error { text += e.GetText(); return nil }, func(err error) error { return err })
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if got := turn(); got != "kept" {
		t.Fatalf("first turn: %q", got)
	}
	if got := turn(); got != "given back synthetic state: synthetic record line\n" {
		t.Fatalf("second turn: %q", got)
	}
}
