package registrar

import (
	"context"
	"fmt"
	"testing"
)

func dispatch(op string) Proposal {
	return Proposal{Principal: "device", Op: op, At: 1, Command: Command{Kind: KindDispatch, Method: "plugin.tool", Call: "call-" + op, Key: "tool", Generation: "v1", Value: []byte("input")}}
}

func TestReconcileAcrossLeadershipChange(t *testing.T) {
	machine := NewMachine(localEpoch)
	machine.Reconcile(3)
	proposal := dispatch("run")
	first := machine.Apply(1, proposal)
	if first.Status != Pending || first.Call != "call-run" {
		t.Fatal(first)
	}
	back, err := DecodeMachine(machine.Encode())
	if err != nil {
		t.Fatal(err)
	}
	back.Reconcile(3)
	if got := back.Apply(2, proposal); got != first {
		t.Fatal(got)
	}
	back.Reconcile(4)
	if got := back.Apply(3, proposal); got.Status != Unknown {
		t.Fatal(got)
	}
	finish := Proposal{Principal: "device", Op: "finish", At: 2, Command: Command{Kind: KindComplete, Key: "run", Call: first.Call, Generation: "v1", IfRevision: first.Revision, Outcome: Done}}
	if got := back.Apply(4, finish); got.Code != CodeConflict {
		t.Fatal(got)
	}
	finish.Command.Kind = KindAck
	finish.Principal = "other"
	if got := back.Apply(5, finish); got.Code != CodeConflict {
		t.Fatal(got)
	}
	finish.Principal = "device"
	if got := back.Apply(6, finish); got.Code != CodeOK {
		t.Fatal(got)
	}
	if got := back.Apply(7, proposal); got.Status != Failed {
		t.Fatal(got)
	}
}

func TestPendingBoundAndCompletion(t *testing.T) {
	machine := NewMachine(localEpoch)
	for index := uint64(1); index <= 64; index++ {
		if got := machine.Apply(index, dispatch(fmt.Sprint(index))); got.Status != Pending {
			t.Fatal(got)
		}
	}
	extra := dispatch("extra")
	if got := machine.Apply(65, extra); got.Code != CodeLedgerFull {
		t.Fatal(got)
	}
	extra.Principal = "other"
	if got := machine.Apply(66, extra); got.Status != Pending {
		t.Fatal(got)
	}
	first, _, ok := machine.Op("device", "1", 10*ledgerAge)
	if !ok {
		t.Fatal("pending operation expired")
	}
	finish := Proposal{Principal: "device", Op: "finish", At: 3, Command: Command{Kind: KindComplete, Key: "1", Call: first.Call, Generation: "v2", IfRevision: first.Revision, Outcome: Done, Value: make([]byte, 1025)}}
	if got := machine.Apply(67, finish); got.Code != CodeConflict {
		t.Fatal(got)
	}
	finish.Command.Generation = "v1"
	if got := machine.Apply(68, finish); got.Code != CodeOK {
		t.Fatal(got)
	}
	if got := machine.Apply(69, dispatch("1")); got.Status != Done || got.Data != "" {
		t.Fatal(got)
	}
	if got := machine.Apply(70, dispatch("extra")); got.Status != Pending {
		t.Fatal(got)
	}
}

func TestReconciledLedgerCapacitySurvivesSnapshot(t *testing.T) {
	machine := NewMachine(localEpoch)
	for index := uint64(1); index <= 64; index++ {
		machine.Apply(index, dispatch(fmt.Sprint(index)))
	}
	machine.Reconcile(1)
	back, err := DecodeMachine(machine.Encode())
	if err != nil {
		t.Fatal(err)
	}
	for index := uint64(65); index <= ledgerEntries; index++ {
		proposal := dispatch(fmt.Sprint(index))
		proposal.Principal = fmt.Sprintf("user-%d", index/32)
		left, right := machine.Apply(index, proposal), back.Apply(index, proposal)
		if left != right {
			t.Fatalf("snapshot changed admission at %d: %v %v", index, left, right)
		}
		if left.Code == CodeLedgerFull {
			if _, _, ok := machine.Op("device", "1", 7*ledgerAge); !ok {
				t.Fatal("pressure evicted unknown call")
			}
			if _, _, ok := machine.Op("device", "1", 7*ledgerAge+2); ok {
				t.Fatal("unknown call retained past seven days")
			}
			return
		}
	}
	t.Fatal("protected records exceeded ledger capacity")
}

type operationStore map[string][]byte

func (store operationStore) Save(_ []Entry, rows map[string][]byte) error {
	for id, row := range rows {
		if row == nil {
			delete(store, id)
		} else {
			store[id] = row
		}
	}
	return nil
}

func TestLostReplySurvivesRestart(t *testing.T) {
	store := operationStore{}
	ledger, err := NewLocalFrom(nil, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Write(context.Background(), dispatch("run")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		var rows [][]byte
		for _, row := range store {
			rows = append(rows, row)
		}
		back, err := NewLocalFrom(nil, store, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := back.RestoreLedger(rows); err != nil {
			t.Fatal(err)
		}
		if got, err := back.Write(context.Background(), dispatch("run")); err != nil || got.Status != Unknown {
			t.Fatal(got, err)
		}
	}
}

func TestLedgerIdleUnknownAdmission(t *testing.T) {
	machine := NewMachine(localEpoch)
	for index := uint64(1); index <= 64; index++ {
		if got := machine.Apply(index, dispatch(fmt.Sprint(index))); got.Status != Pending {
			t.Fatal(got)
		}
	}
	machine.Reconcile(2)
	back, err := DecodeMachine(machine.Encode())
	if err != nil {
		t.Fatal(err)
	}
	next := dispatch("next")
	next.At = 8 * ledgerAge
	if _, ok, err := machine.Lookup("device", "1", next.At); ok || err != nil {
		t.Fatal(ok, err)
	}
	for _, replica := range []*Machine{machine, back} {
		if got := replica.Apply(65, next); got.Status != Pending {
			t.Fatal(got)
		}
	}
	if machine.Hash() != back.Hash() {
		t.Fatal("snapshot changed expiry")
	}
}

func TestLedgerSkewPreservesOtherUnknowns(t *testing.T) {
	machine := NewMachine(localEpoch)
	quiet := dispatch("lost")
	quiet.Principal = "quiet"
	if got := machine.Apply(1, quiet); got.Status != Pending {
		t.Fatal(got)
	}
	machine.Reconcile(1)
	skewed := dispatch("fast")
	skewed.Principal, skewed.At = "skewed", 10*ledgerAge
	if got := machine.Apply(2, skewed); got.Status != Pending {
		t.Fatal(got)
	}
	if got, ok, err := machine.Lookup("quiet", "lost", clockStep+1); err != nil || !ok || got.Result.Status != Unknown {
		t.Fatal(got, ok, err)
	}
	back, err := DecodeMachine(machine.Encode())
	if err != nil {
		t.Fatal(err)
	}
	quiet.Op, quiet.At = "next", 8*ledgerAge
	for _, replica := range []*Machine{machine, back} {
		if got := replica.Apply(3, quiet); got.Status != Pending {
			t.Fatal(got)
		}
	}
	if machine.Hash() != back.Hash() {
		t.Fatal("clock skew changed expiry across snapshot restore")
	}
}
