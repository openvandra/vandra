package node

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// An app relaunching its Node for a new build has the Node's Exit refuse
// new runs, as busy, and lets one a borrower has running finish before
// the Node goes: the borrower's answer is not cut.
func TestRelaunchLetsBorrowedRunsFinishFirst(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	e := standaloneEngine{entered: make(chan struct{}), ended: make(chan struct{})}
	x := runStandaloneExit(t, ctx, e)
	h := &hostedExit{dir: x.dir, cancel: func(error) {}}
	relaunching := make(chan struct{}, 1)
	detached := make(chan struct{})
	m := newUpdateManager(ctx, t.TempDir(), 0, UpdateConfig{Relaunched: true, Relaunching: relaunching, Detach: func() { close(detached) }},
		slog.New(slog.DiscardHandler), func(app.UpdateInfo) {})
	m.drain = h.Drain
	m.first = time.Hour
	go m.run()

	head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "synthetic"})
	turn, _ := proto.Marshal(&apppb.BridgeTurn{})
	running, err := x.cl.OpenChannel(ctx, "bridge.turn", head)
	if err != nil {
		t.Fatal(err)
	}
	if err := bridge.WriteChunked(ctx, running, turn); err != nil {
		t.Fatal(err)
	}
	<-e.entered

	relaunching <- struct{}{}
	busy := false
	for !busy && ctx.Err() == nil {
		busy = refusedBusy(ctx, x.cl, head, turn)
		if !busy {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !busy {
		t.Fatal("a new run was taken while draining")
	}
	select {
	case <-detached:
		t.Fatal("the Node went with a borrowed run still going")
	case <-time.After(2 * drainPoll):
	}

	// The borrower stops its run; the Node goes.
	if err := running.Send(ctx, []byte{}); err != nil {
		t.Fatal(err)
	}
	<-e.ended
	select {
	case <-detached:
	case <-ctx.Done():
		t.Fatal("the Node did not go once its runs finished")
	}
}

// refusedBusy says whether the Exit turned a new run away as busy.
func refusedBusy(ctx context.Context, cl *state.Client, head, turn []byte) bool {
	var failure *state.Failure
	ch, err := cl.OpenChannel(ctx, "bridge.turn", head)
	if err == nil {
		defer func() { _ = ch.Close() }()
		if err = bridge.WriteChunked(ctx, ch, turn); err == nil {
			var b []byte
			if b, err = bridge.ReadChunked(ctx, ch, 4096); err == nil {
				e := &apppb.BridgeEvent{}
				return proto.Unmarshal(b, e) == nil && e.GetError().GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY
			}
		}
	}
	return errors.As(err, &failure) && failure.Code == "busy"
}

// A drain deadline belongs to the updater, never to the borrower.
func TestUpdateDrainTimeoutResumesWithoutCancellingRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	e := standaloneEngine{entered: make(chan struct{}), ended: make(chan struct{})}
	x := runStandaloneExit(t, ctx, e)
	h := &hostedExit{dir: x.dir, cancel: func(error) {}}
	head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "synthetic"})
	turn, _ := proto.Marshal(&apppb.BridgeTurn{})
	running, err := x.cl.OpenChannel(ctx, "bridge.turn", head)
	if err != nil {
		t.Fatal(err)
	}
	if err = bridge.WriteChunked(ctx, running, turn); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	a := &app.App{}
	m := &updateManager{pauseTurns: a.PauseTurns, drain: h.Drain}
	wait, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	if _, err := m.preparePlanned(wait, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drain: %v", err)
	}
	resume, err := a.PauseTurns(false)
	if err != nil {
		t.Fatal("turn admission still paused", err)
	}
	resume()
	if refusedBusy(ctx, x.cl, head, turn) {
		t.Fatal("borrowed runs still refused")
	}
	select {
	case <-e.ended:
		t.Fatal("drain cancelled the borrowed run")
	default:
	}
	if err := running.Send(ctx, []byte{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.ended:
	case <-ctx.Done():
		t.Fatal("borrower could not stop its own run")
	}
}
