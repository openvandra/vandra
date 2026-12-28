package exit

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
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
	h.records[hex.EncodeToString(g.Id)] = &hostGrant{Grant: g, InviteKey: make([]byte, 32), Spent: true}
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

func TestActiveRunsIsReadOnly(t *testing.T) {
	h, peer, open := hostWithGrant(t, t.TempDir())
	if n := h.ActiveRuns(); n != 0 {
		t.Fatalf("initial ActiveRuns = %d, want 0", n)
	}
	_, finish1, err := h.Begin(t.Context(), peer, open)
	if err != nil {
		t.Fatal(err)
	}
	if n := h.ActiveRuns(); n != 1 {
		t.Fatalf("ActiveRuns = %d, want 1", n)
	}
	// ActiveRuns must not block new runs like Drain does.
	_, finish2, err := h.Begin(t.Context(), peer, open)
	if err != nil {
		t.Fatalf("second run after ActiveRuns: %v", err)
	}
	if n := h.ActiveRuns(); n != 2 {
		t.Fatalf("ActiveRuns = %d, want 2", n)
	}
	finish1(nil)
	finish2(nil)
	if n := h.ActiveRuns(); n != 0 {
		t.Fatalf("final ActiveRuns = %d, want 0", n)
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

type closingEngine struct {
	recordEngine
	reported chan struct{}
}

func (e closingEngine) Serve(ctx context.Context, _ bridge.BridgeCaller, _ *bridge.Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	for _, u := range []*apppb.BridgeUsage{{Input: 7}, {Input: 7, Output: 3, ContextWindow: 1000}} {
		if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: u}}); err != nil {
			return err
		}
	}
	if e.reported != nil {
		close(e.reported)
		<-ctx.Done()
	}
	return ctx.Err()
}

type blockedIO func()

func (block blockedIO) Write(p []byte) (int, error) {
	block()
	return len(p), nil
}

func (block blockedIO) Models(context.Context) map[string][]*apppb.Model {
	block()
	return map[string][]*apppb.Model{"gate": {{Id: "synthetic"}}}
}

func TestExitSettlesWithBlockedIO(t *testing.T) {
	for _, stage := range []string{"log", "catalog", "window"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			h, peer, open := hostWithGrant(t, dir)
			db, err := OpenDatabase(filepath.Join(dir, "exit.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			entered, release := make(chan struct{}), make(chan struct{})
			block := blockedIO(sync.OnceFunc(func() {
				close(entered)
				<-release
			}))
			e := closingEngine{}
			s := Server{Grants: h, Limits: e, Database: db}
			unblock := func() { close(release) }
			switch stage {
			case "log":
				e.reported = make(chan struct{})
			case "catalog":
				s.Catalog, s.Windows = block, &Windows{}
			case "window":
				s.Windows = &Windows{}
				if err := s.Windows.Keep(db); err != nil {
					t.Fatal(err)
				}
				s.Windows.Learn("gate", "", "synthetic", 500)
				s.Windows.mu.Lock()
				unblock = s.Windows.mu.Unlock
				// Let the catalog return, but hold the window lock past shutdown.
				s.Catalog = blockedIO(func() { close(entered) })
			}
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
				turn := &apppb.BridgeTurn{Model: "synthetic"}
				s.run(ctx, finish, &answers, a, peer, open, e, nil, turn, s.record(peer), time.Now(), time.Now())
			}()
			if stage == "log" {
				select {
				case <-e.reported:
				case <-returned:
					t.Fatal("run returned before reporting usage")
				}
				defer slog.SetDefault(slog.Default())
				slog.SetDefault(slog.New(slog.NewTextHandler(block, nil)))
				h.CancelTurns()
			}
			select {
			case <-entered:
			case <-returned:
				t.Fatalf("run returned without blocking on %s", stage)
			}
			stopped := make(chan struct{})
			go func() {
				h.StopTurns()
				close(stopped)
			}()
			select {
			case <-stopped:
			case <-time.After(TurnStopLimit + 3*time.Second):
				t.Errorf("shutdown waited for blocked %s", stage)
			}
			checkSavedUsage(t, dir)
			unblock()
			<-returned
			<-stopped
			checkSavedUsage(t, dir)
			if stage != "log" {
				events, _, _, _, _ := answers.next(a, 0)
				if len(events) != 1 {
					t.Error("late event changed the answer")
				}
			}
			if stage == "catalog" && window(s.Windows, "gate", "", "synthetic") != 0 {
				t.Error("late catalog result changed the window")
			}
			if stage == "window" {
				var reopened Windows
				keepWindows(t, &reopened, filepath.Join(dir, "exit.db"))
				live := window(s.Windows, "gate", "", "synthetic")
				disk := window(&reopened, "gate", "", "synthetic")
				if live != 500 || disk != 500 {
					t.Errorf("window after shutdown: memory %d, disk %d, want 500 in both", live, disk)
				}
			}
		})
	}
}

func checkSavedUsage(t *testing.T, dir string) {
	t.Helper()
	saved, err := OpenHost(dir)
	if err != nil {
		t.Error(err)
	} else if g := saved.Grants(); len(g) != 1 || g[0].Turns != 1 || g[0].InputTokens != 7 || g[0].OutputTokens != 3 {
		t.Error("wrong grant usage on disk")
	}
	history, err := OpenDatabase(filepath.Join(dir, "exit.db"))
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = history.Close() }()
	var requests, input, output int
	err = history.db.QueryRow("SELECT coalesce(sum(requests),0), coalesce(sum(input),0), coalesce(sum(output),0) FROM hourly").Scan(&requests, &input, &output)
	if err != nil || requests != 1 || input != 7 || output != 3 {
		t.Errorf("hourly requests/input/output: %d/%d/%d, %v", requests, input, output, err)
	}
}
