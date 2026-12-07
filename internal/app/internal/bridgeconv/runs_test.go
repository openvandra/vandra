package bridgeconv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

type diskRun struct {
	Conversation
	path string
}

func (r *diskRun) Conv() *Conversation { return &r.Conversation }
func (*diskRun) Alive() bool           { return true }
func (r *diskRun) Close()              { _ = os.RemoveAll(r.path) }

func TestReleaseWaitsForStartingRunCleanup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runs := &Runs[*diskRun]{Max: 1}
	path := filepath.Join(t.TempDir(), "conversation")
	entered := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		_, _, err := runs.Claim(ctx, "key", "session", &apppb.BridgeTurn{}, func(*diskRun) bool { return true },
			func(ctx context.Context) (*diskRun, Input, error) {
				if err := os.WriteFile(path, []byte("synthetic conversation"), 0o600); err != nil {
					return nil, Input{}, err
				}
				close(entered)
				<-ctx.Done()
				return &diskRun{path: path}, Input{}, nil
			})
		finished <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	runs.CloseSession("session", true)
	if err := <-finished; !errors.Is(err, ErrClosed) {
		t.Fatalf("claim: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("released run retained its conversation: %v", err)
	}
}

// A request retried while it is still being answered waits for it, as
// the requester is told, rather than having another run answer it again.
func TestRetryOfARequestBeingAnsweredIsBusy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	runs := &Runs[*diskRun]{Max: 4}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "synthetic"}}}}
	starts := 0
	start := func(context.Context) (*diskRun, Input, error) {
		starts++
		return &diskRun{path: filepath.Join(t.TempDir(), "run")}, Input{}, nil
	}
	fits := func(*diskRun) bool { return true }
	first, _, err := runs.Claim(ctx, "group", "session", turn, fits, start)
	if err != nil {
		t.Fatal(err)
	}
	var refused *Refusal
	if _, _, err := runs.Claim(ctx, "group", "session", turn, fits, start); !errors.As(err, &refused) ||
		refused.Kind != apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY || starts != 1 {
		t.Fatalf("retry: %v, %d runs started", err, starts)
	}
	// Another conversation of the group is answered beside it.
	other := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "another"}}}}
	if _, _, err := runs.Claim(ctx, "group", "session", other, fits, start); err != nil || starts != 2 {
		t.Fatalf("another conversation: %v, %d runs started", err, starts)
	}
	runs.Release(first, true)
}
