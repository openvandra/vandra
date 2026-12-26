package pi

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

func TestPiAnswersOnlyForTheExecutionItAcknowledged(t *testing.T) {
	// Short, as a Unix socket's path must be.
	holds, err := os.MkdirTemp("", "vh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(holds) })
	a := &Agent{Holds: holds}
	s := app.SessionRef{ID: "s-receipt"}
	socket, err := a.socket(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	out := &recorder{}
	out.onReceipt = func(id string) {
		if held, err := agentprocess.ReadReceipt(socket); err != nil || held != id || !app.ValidReceipt(id) {
			t.Errorf("acknowledged %q with %q persisted (%v)", id, held, err)
		}
	}
	if err := a.acknowledge(s, out); err != nil {
		t.Fatal(err)
	}
	acked := out.receipts[0]
	// Left running, for the next Node or as track of it was lost, the
	// execution keeps its receipt.
	detached, cancel := context.WithCancelCause(context.Background())
	cancel(app.ErrDetached)
	a.ended(detached, s, app.ErrDetached)
	a.ended(context.Background(), s, app.ErrLostTrack)
	if held, _ := agentprocess.ReadReceipt(socket); held != acked {
		t.Fatalf("a running execution holds %q, acknowledged %q", held, acked)
	}
	// Another execution's turn is refused before any process is touched.
	other := s
	other.Receipt = agentprocess.NewReceipt()
	o := &recorder{}
	if err := a.Reattach(context.Background(), other, o); !errors.Is(err, app.ErrReceiptMismatch) {
		t.Fatalf("another execution's turn: %v", err)
	}
	if len(o.receipts) != 0 {
		t.Fatalf("another execution's turn was given %v", o.receipts)
	}
	// Its own turn, with no pi held in it, is not answered for, and the
	// receipt is forgotten.
	same := s
	same.Receipt = acked
	if err := a.Reattach(context.Background(), same, o); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("an execution no pi holds: %v", err)
	}
	if len(o.receipts) != 0 {
		t.Fatalf("an execution no pi holds was given %v", o.receipts)
	}
	if err := a.Reattach(context.Background(), same, o); !errors.Is(err, app.ErrReceiptMismatch) {
		t.Fatalf("an ended execution: %v", err)
	}
}
