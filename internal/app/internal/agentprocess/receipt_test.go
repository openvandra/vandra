package agentprocess

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAReceiptIsPersistedBeforeItIsAcknowledged(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "0123456789abcdef")
	var acked []string
	ack := func(r string) error {
		held, err := ReadReceipt(socket)
		if err != nil || held != r {
			t.Errorf("acknowledged %q with %q persisted (%v)", r, held, err)
		}
		acked = append(acked, r)
		return nil
	}
	if err := Acknowledge(socket, ack); err != nil {
		t.Fatal(err)
	}
	// A new turn replaces it whole, leaving nothing half written.
	if err := Acknowledge(socket, ack); err != nil {
		t.Fatal(err)
	}
	if len(acked) != 2 || acked[0] == acked[1] || len(acked[0]) != 32 {
		t.Fatalf("receipts %v", acked)
	}
	if entries, _ := os.ReadDir(filepath.Dir(socket)); len(entries) != 1 {
		t.Fatalf("left %d files", len(entries))
	}
	// An acknowledgement refused leaves it persisted, never acknowledged.
	refused := errors.New("refused")
	if err := Acknowledge(socket, func(string) error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("acknowledging: %v", err)
	}
}

func TestOnlyTheHeldExecutionIsHeld(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "0123456789abcdef")
	var held string
	if err := Acknowledge(socket, func(r string) error { held = r; return nil }); err != nil {
		t.Fatal(err)
	}
	if same, err := Holds(socket, NewReceipt()); same || err != nil {
		t.Fatalf("another execution held: %v %v", same, err)
	}
	if same, err := Holds(socket, held); !same || err != nil {
		t.Fatalf("its own execution: %v %v", same, err)
	}
	// A turn without a receipt is never held by its absence.
	if same, err := Holds(filepath.Join(filepath.Dir(socket), "fedcba9876543210"), ""); same || err != nil {
		t.Fatalf("an empty receipt held: %v %v", same, err)
	}
	// Ended, it answers for none.
	if err := ClearReceipt(socket); err != nil {
		t.Fatal(err)
	}
	if err := ClearReceipt(socket); err != nil {
		t.Fatal(err)
	}
	if same, err := Holds(socket, held); same || err != nil {
		t.Fatalf("a process at rest held: %v %v", same, err)
	}
}

func TestAnOversizedReceiptFileIsRefused(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "0123456789abcdef")
	if err := os.WriteFile(receiptPath(socket), []byte(strings.Repeat("a", maxReceiptFile+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadReceipt(socket); err == nil {
		t.Fatal("read an oversized receipt")
	}
	if same, err := Holds(socket, strings.Repeat("a", maxReceiptFile+1)); same || err == nil {
		t.Fatalf("held an oversized receipt: %v %v", same, err)
	}
}
