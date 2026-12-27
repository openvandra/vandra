package node

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

type shutdownEngine struct {
	standaloneEngine
	dir, mode string
	forced    chan struct{}
}

func (e *shutdownEngine) Engine(string) bridge.Engine { return e }

func (e *shutdownEngine) BeginShutdownWithin(wait time.Duration) func() {
	timer := time.AfterFunc(wait, func() { close(e.forced) })
	return func() { timer.Stop() }
}

func (e *shutdownEngine) Serve(ctx context.Context, _ bridge.BridgeCaller, _ *bridge.Provider, _ *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{Input: 7, Output: 3}}}); err != nil {
		return err
	}
	if e.mode == "slow" {
		<-ctx.Done()
		time.Sleep(100 * time.Millisecond)
	} else {
		<-e.forced
	}
	if err := os.WriteFile(filepath.Join(e.dir, "engine-ended"), []byte(e.mode), 0o600); err != nil {
		return err
	}
	return ctx.Err()
}

func shutdownTestServices(dir, mode string, base standaloneEngine) (ExitServices, error) {
	db, err := exit.OpenDatabase(filepath.Join(dir, "exit.db"))
	if err != nil {
		return ExitServices{}, err
	}
	e := &shutdownEngine{standaloneEngine: base, dir: dir, mode: mode, forced: make(chan struct{})}
	return ExitServices{
		Server: exit.Server{Engines: e, Providers: e, Catalog: e, Limits: e, Database: db},
		Close:  func() { _ = db.Close() },
	}, nil
}

func TestHostedExitShutdownUsage(t *testing.T) {
	for _, mode := range []string{"slow", "forced"} {
		t.Run(mode, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "exit-stop-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			if err := os.WriteFile(filepath.Join(dir, "shutdown-mode"), []byte(mode), 0o600); err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			var log lockedLog
			h := &hostedExit{dir: dir, exe: exe, relays: func() []string { return nil }, log: slog.New(slog.NewTextHandler(&log, nil))}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			if err := h.SetEnabled(ctx, true); err != nil {
				t.Fatal(err)
			}
			stopping := false
			t.Cleanup(func() {
				if !stopping {
					_ = h.SetEnabled(context.Background(), false)
				}
			})
			code, err := h.ask(ctx, ExitRequest{Command: "offer", Label: "synthetic caller", Entries: []*apppb.ExitEntry{{Agent: "synthetic"}}, Days: 1})
			if err != nil {
				t.Fatal(err)
			}
			_, cl := connectExitOffer(t, ctx, code)
			head, _ := proto.Marshal(&apppb.EngineOpen{Agent: "synthetic"})
			ch, err := cl.OpenChannel(ctx, "bridge.turn", head)
			if err != nil {
				t.Fatal(err)
			}
			turn, _ := proto.Marshal(&apppb.BridgeTurn{})
			if err := bridge.WriteChunked(ctx, ch, turn); err != nil {
				t.Fatal(err)
			}
			b, err := bridge.ReadChunked(ctx, ch, 4096)
			ev := &apppb.BridgeEvent{}
			if err != nil || proto.Unmarshal(b, ev) != nil || ev.GetUsage().GetInput() != 7 {
				t.Fatalf("usage did not reach the borrower: %v", err)
			}
			// Keep a database writer in the way while the slow engine exits.
			if mode == "slow" {
				db, err := sql.Open("sqlite", filepath.Join(dir, "exit.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = db.Close() }()
				if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
					t.Fatal(err)
				}
				time.AfterFunc(250*time.Millisecond, func() { _, _ = db.Exec("ROLLBACK") })
			}
			stopping = true
			stopped := make(chan error, 1)
			go func() { stopped <- h.SetEnabled(context.Background(), false) }()
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(exitChildWait + 2*time.Second):
				t.Fatal("hosted Exit did not stop")
			}
			if b, err := os.ReadFile(filepath.Join(dir, "engine-ended")); err != nil || string(b) != mode {
				t.Error("child did not finish the engine before exit")
			}
			if !strings.Contains(log.String(), "exit status 0") {
				t.Errorf("child did not exit cleanly: %s", log.String())
			}
			checkShutdownUsage(t, dir)
		})
	}
}

func checkShutdownUsage(t *testing.T, dir string) {
	t.Helper()
	host, err := exit.OpenHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	if g := host.Grants(); len(g) != 1 || g[0].Turns != 1 || g[0].InputTokens != 7 || g[0].OutputTokens != 3 {
		t.Error("grant usage was not recorded exactly once")
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n, in, out int
	if err := db.QueryRow("SELECT total(requests), total(input), total(output) FROM hourly").Scan(&n, &in, &out); err != nil {
		t.Fatal(err)
	}
	if n != 1 || in != 7 || out != 3 {
		t.Errorf("hourly requests/input/output = %d/%d/%d, want 1/7/3", n, in, out)
	}
}
