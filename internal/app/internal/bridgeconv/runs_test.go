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
	runs := &Runs[*diskRun]{Max: 1, Idle: time.Minute}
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
	runs.CloseSession("session")
	if err := <-finished; !errors.Is(err, ErrClosed) {
		t.Fatalf("claim: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("released run retained its conversation: %v", err)
	}
}
