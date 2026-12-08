package app

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/recordstore"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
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
		err := exchangeBridge(f.ctx, cl, nil, &apppb.EngineOpen{Agent: "gate", Session: "opaque-session"}, callerAnswers{records: records},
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

// lateRecordEngine answers, then keeps a record of several pieces once
// told to: as an engine gives the record of an answer after its stop.
type lateRecordEngine struct {
	*caller
	keep chan struct{}
}

func (e *lateRecordEngine) Serve(ctx context.Context, by BridgeCaller, _ *Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "whole"}}); err != nil {
		return err
	}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_END}}}); err != nil {
		return err
	}
	<-e.keep
	data := bytes.Repeat([]byte("synthetic record line\n"), 3*bridge.MaxRecordPiece/22)
	for off := 0; off < len(data); off += bridge.MaxRecordPiece {
		piece := data[off:min(off+bridge.MaxRecordPiece, len(data))]
		rec := &apppb.BridgeRecord{Session: "engine-session", Offset: int64(off), Data: piece}
		if off+len(piece) == len(data) {
			rec.Size, rec.State = int64(len(data)), []byte("synthetic state")
		}
		if err := by.Records.Keep(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

// A borrower's answer ends at its stop, the agent not waiting on the
// record the engine gives after it; the record is still kept, and the
// client let go only then.
func TestExitAnswerEndsBeforeItsRecordIsKept(t *testing.T) {
	f := exitHost(t)
	e := &lateRecordEngine{f.app.agent("gate").(*caller), make(chan struct{})}
	f.app.gens.register(Offered{ID: "gate", Name: "Synthetic late record engine", Agent: e}, "")
	records := (&recordstore.Store{Root: t.TempDir()}).For("session", "gate", "conversation")
	kp, share, _ := f.redeem(t)
	cl := f.client(t, kp, share)
	released := make(chan struct{})
	ctx, cancel := context.WithCancel(f.ctx)
	text := ""
	err := exchangeBridge(ctx, cl, func() { close(released) }, &apppb.EngineOpen{Agent: "gate", Session: "opaque-session"}, callerAnswers{records: records},
		&apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "hello"}}}},
		func(e *apppb.BridgeEvent) error { text += e.GetText(); return nil }, func(err error) error { return err })
	// The request ends with its answer, as an agent's does.
	cancel()
	if err != nil || text != "whole" {
		t.Fatalf("answer %q, %v", text, err)
	}
	close(e.keep)
	select {
	case <-released:
	case <-time.After(10 * time.Second):
		t.Fatal("the record after the answer was never read")
	}
	heads, err := records.Recall(f.ctx, &apppb.BridgeRecall{})
	if err != nil || len(heads.GetRecords()) != 1 || string(heads.GetRecords()[0].GetState()) != "synthetic state" {
		t.Fatalf("record kept: %v, %v", heads, err)
	}
}
