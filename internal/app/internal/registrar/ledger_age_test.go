package registrar

import (
	"fmt"
	"testing"
)

// An op older than a day answers nothing: neither one applied after a
// newer one, which eviction in index order reaches last, nor one retried
// against a ledger idle since.
func TestLedgerAgeHoldsOutOfOrderAndWhenIdle(t *testing.T) {
	m := NewMachine(epoch1)
	i := uint64(0)
	apply := func(op string, at int64) Result {
		i++
		return m.Apply(i, Proposal{Op: op, Principal: "p", At: at, Command: Command{Kind: KindPut, Key: "k" + op, Value: []byte("v")}})
	}
	apply("new", 10*clockStep)
	apply("old", 0)
	for h := range 26 {
		apply(fmt.Sprint("t", h), 10*clockStep+int64(h)*clockStep)
	}
	if _, _, ok := m.Op("p", "old", 0); ok {
		t.Fatal("an op a day old, applied after a newer one, still answers")
	}

	idle := NewMachine(epoch1)
	first := idle.Apply(1, Proposal{Op: "x", Principal: "p", At: 1, Command: Command{Kind: KindPut, Key: "k", Value: []byte("v")}})
	again := idle.Apply(2, Proposal{Op: "x", Principal: "p", At: 1 + ledgerAge + 1, Command: Command{Kind: KindPut, Key: "k", Value: []byte("v")}})
	if again == first {
		t.Fatalf("a retry a day later was answered from an idle ledger: %+v", again)
	}
}
