package exit

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

type heldUsageEngine struct {
	recordEngine
	input             int64
	reported, release chan struct{}
}

func (e heldUsageEngine) Serve(_ context.Context, _ bridge.BridgeCaller, _ *bridge.Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{Input: e.input}}}); err != nil {
		return err
	}
	close(e.reported)
	<-e.release
	return nil
}

// A failed write must not hold up the other store or another turn, even
// when the diagnostic cannot be written.
func TestExitSettlesWithBlockedSaveError(t *testing.T) {
	for _, store := range []string{"grant", "database"} {
		t.Run(store, func(t *testing.T) {
			dir := t.TempDir()
			h, peer, open := hostWithGrant(t, dir)
			path := filepath.Join(dir, "exit.db")
			db, err := OpenDatabase(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			var runs sync.WaitGroup
			start := func(input int64) chan struct{} {
				t.Helper()
				e := heldUsageEngine{input: input, reported: make(chan struct{}), release: make(chan struct{})}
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
				runs.Go(func() {
					s.run(ctx, finish, &answers, a, peer, open, e, nil, &apppb.BridgeTurn{}, s.record(peer), time.Now(), time.Now())
				})
				<-e.reported
				return e.release
			}
			first, second := start(7), start(13)
			wantGrant, wantRequests, wantInput := int64(13), 2, 20
			if store == "grant" {
				h.file.syncDir = func(*os.File) error {
					h.file.syncDir = nil
					return errors.New("synthetic sync failure")
				}
			} else {
				wantGrant, wantRequests, wantInput = 20, 1, 13
				if _, err := db.db.Exec(`CREATE TRIGGER fail_first BEFORE INSERT ON hourly
 WHEN NEW.input=7 BEGIN SELECT RAISE(ABORT, 'synthetic insert failure'); END`); err != nil {
					t.Fatal(err)
				}
			}
			entered, release := make(chan struct{}), make(chan struct{})
			block := blockedIO(sync.OnceFunc(func() {
				close(entered)
				<-release
			}))
			defer slog.SetDefault(slog.Default())
			slog.SetDefault(slog.New(slog.NewTextHandler(block, &slog.HandlerOptions{Level: slog.LevelError})))
			h.CancelTurns()
			close(first)
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Error("missing save error diagnostic")
			}
			close(second)
			stopped := make(chan struct{})
			go func() {
				h.StopTurns()
				close(stopped)
			}()
			defer func() {
				close(release)
				runs.Wait()
				<-stopped
			}()
			select {
			case <-stopped:
			case <-time.After(TurnStopLimit + 3*time.Second):
				t.Errorf("shutdown waited for blocked %s error", store)
			}
			saved, err := OpenHost(dir)
			if err != nil {
				t.Fatal(err)
			}
			if g := saved.Grants(); len(g) != 1 || g[0].Turns != 2 || g[0].InputTokens != wantGrant {
				t.Errorf("wrong grant usage while logging, want 2 turns and %d input", wantGrant)
			}
			history, err := OpenDatabase(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = history.Close() }()
			var requests, input int
			err = history.db.QueryRow("SELECT coalesce(sum(requests),0), coalesce(sum(input),0) FROM hourly").Scan(&requests, &input)
			if err != nil || requests != wantRequests || input != wantInput {
				t.Errorf("hourly requests/input while logging: %d/%d, %v, want %d/%d", requests, input, err, wantRequests, wantInput)
			}
		})
	}
}
