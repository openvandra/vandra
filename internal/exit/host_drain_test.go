package exit

import (
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

func hostWithGrant(t *testing.T, dir string) (*Host, keywire.Peer, *apppb.EngineOpen) {
	t.Helper()
	h, err := OpenHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	caller := [32]byte{9}
	g := &apppb.ExitGrant{Id: make([]byte, 16), Label: "synthetic", Entries: []*apppb.ExitEntry{{Agent: "gate"}}, ExpiresMs: NoExpiry, Caller: caller[:]}
	g.Id[0] = 1
	h.records[hex.EncodeToString(g.Id)] = &hostGrant{Grant: g, Spent: true}
	peer := keywire.Peer{Role: keywire.RoleGuest, Key: keywire.Key(caller), Guest: &keywire.GuestPeer{Anonymous: true, Share: [16]byte(g.Id), Grant: []byte(GrantMarker)}}
	open := &apppb.EngineOpen{Agent: "gate"}
	return h, peer, open
}

// Draining for an update refuses new runs as busy, so that borrowers try
// again, lets those running finish, and says when none is left.
func TestDrainingExitRefusesNewRunsAndCountsRunning(t *testing.T) {
	h, peer, open := hostWithGrant(t, t.TempDir())
	_, finish, err := h.Begin(t.Context(), peer, open)
	if err != nil {
		t.Fatal(err)
	}
	if n := h.Drain(); n != 1 {
		t.Fatalf("running while draining: %d", n)
	}
	var busy *state.Rejection
	if _, _, err := h.Begin(t.Context(), peer, open); !errors.As(err, &busy) || busy.Code != "busy" {
		t.Fatalf("a new run while draining: %v", err)
	}
	finish(&apppb.BridgeUsage{})
	if n := h.Drain(); n != 0 {
		t.Fatalf("running once finished: %d", n)
	}
	h.Resume()
	ctx, finish, err := h.Begin(t.Context(), peer, open)
	if err != nil {
		t.Fatalf("a run after resuming: %v", err)
	}
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("a run of a grant with no expiry has a deadline")
	}
	finish(nil)
	// A late resume of a cancelled update cannot reopen a stopping host.
	h.StopTurns()
	h.Resume()
	if _, _, err := h.Begin(t.Context(), peer, open); !errors.As(err, &busy) || busy.Code != "busy" {
		t.Fatalf("a new run after shutdown: %v", err)
	}
}

type lateEngine struct {
	recordEngine
	reported, late chan error
	release        chan struct{}
}

func (e lateEngine) Serve(_ context.Context, _ bridge.BridgeCaller, _ *bridge.Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	report := func(n int64) error {
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{Input: n}}})
	}
	e.reported <- report(7)
	<-e.release
	e.late <- report(99)
	return nil
}

// No shutdown hook and no response to cancellation. After accounting closes,
// even a new event followed by a normal return cannot settle the run again.
func TestExitSettlesUnresponsiveEngineOnce(t *testing.T) {
	dir := t.TempDir()
	h, peer, open := hostWithGrant(t, dir)
	db, err := OpenDatabase(filepath.Join(dir, "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := lateEngine{reported: make(chan error, 1), late: make(chan error, 1), release: make(chan struct{})}
	s := Server{Grants: h, Limits: e, Database: db}
	var answers Answers
	a, _, err := answers.join([32]byte{1}, 0, false, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, finish, err := h.Begin(t.Context(), peer, open)
	if err != nil {
		t.Fatal(err)
	}
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		s.run(ctx, finish, &answers, a, peer, open, e, nil, &apppb.BridgeTurn{}, s.record(peer), time.Now(), time.Now())
	}()
	if err := <-e.reported; err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		h.StopTurns()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(TurnStopLimit + 3*time.Second):
		close(e.release)
		t.Fatal("shutdown waited for a stuck engine")
	}
	check := func() {
		t.Helper()
		if g := h.Grants(); len(g) != 1 || g[0].Turns != 1 || g[0].InputTokens != 7 || h.Drain() != 0 {
			t.Fatal("wrong grant usage or live turn count")
		}
		var requests, input, cancelled int
		err := db.db.QueryRow("SELECT requests, input, cancelled FROM hourly").Scan(&requests, &input, &cancelled)
		if err != nil || requests != 1 || input != 7 || cancelled != 1 {
			t.Fatalf("hourly requests/input/cancelled: %d/%d/%d, %v", requests, input, cancelled, err)
		}
	}
	check()
	close(e.release)
	<-returned
	if err := <-e.late; !errors.Is(err, context.Canceled) {
		t.Fatalf("late event: %v", err)
	}
	finish(&apppb.BridgeUsage{Input: 99})
	check()
}
