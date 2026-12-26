package registrar

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

func complete(m *Machine, op string, value []byte) Proposal {
	e := m.ledger.entries[opKey{"device", op}]
	return Proposal{Principal: "device", Op: "finish-" + op, At: 2, Command: Command{Kind: KindComplete, Key: op, Call: e.Result.Call, Generation: e.Generation, IfRevision: e.Result.Revision, Outcome: Done, Value: value}}
}

// A snapshot carries every operation as it stands. One that lost the state
// of a dispatch would let it run again.
func TestSnapshotCarriesOperations(t *testing.T) {
	m := NewMachine(epoch1)
	m.Reconcile(1)
	for i, op := range []string{"acknowledged", "unknown"} {
		m.Apply(uint64(i+1), dispatch(op))
	}
	m.Reconcile(2)
	lost := m.ledger.entries[opKey{"device", "acknowledged"}]
	ack := Proposal{Principal: "device", Op: "ack", At: 2, Command: Command{Kind: KindAck, Actor: "person", Key: "acknowledged", Generation: lost.Generation, IfRevision: lost.Result.Revision}}
	if got := m.Apply(3, ack); got.Code != CodeOK {
		t.Fatal(got)
	}
	m.Apply(4, dispatch("done"))
	if got := m.Apply(5, complete(m, "done", []byte("output"))); got.Code != CodeOK {
		t.Fatal(got)
	}
	m.Apply(6, dispatch("pending"))
	back, err := DecodeMachine(m.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if back.Hash() != m.Hash() {
		t.Fatalf("the snapshot changed the state: %+v, was %+v", back.snapshot(), m.snapshot())
	}
	bad := m.ledger.entries[opKey{"device", "pending"}]
	bad.Result.Call = ""
	m.ledger.entries[opKey{"device", "pending"}] = bad
	if _, err := DecodeMachine(m.Encode()); err == nil {
		t.Fatal("accepted a dispatch that names no call")
	}
}

// A ledger full of dispatches still fits a snapshot once each has the
// longest outcome.
func TestSettledLedgerFitsSnapshot(t *testing.T) {
	m := NewMachine(epoch1)
	var calls []Proposal
	index := uint64(0)
	for {
		index++
		p := dispatch(fmt.Sprint(index))
		p.Principal = fmt.Sprint("user-", index/64)
		r := m.Apply(index, p)
		if r.Code == CodeLedgerFull {
			break
		}
		calls = append(calls, Proposal{Principal: p.Principal, Op: "finish-" + p.Op, At: 2, Command: Command{Kind: KindComplete, Key: p.Op, Call: r.Call, Generation: "v1", IfRevision: r.Revision, Outcome: Done, Value: make([]byte, 1024)}})
	}
	for _, p := range calls {
		index++
		if got := m.Apply(index, p); got.Code != CodeOK {
			t.Fatal(got)
		}
	}
	back, err := DecodeMachine(m.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if back.Hash() != m.Hash() || len(back.ledger.entries) != len(calls) {
		t.Fatal("the snapshot lost outcomes", len(back.ledger.entries), len(calls))
	}
}

// Another command applied, or a copy taken, within a term leaves its calls
// running.
func TestTermOutlivesOtherCommands(t *testing.T) {
	m := NewMachine(epoch1)
	m.Reconcile(3)
	m.Apply(1, dispatch("run"))
	if got := m.Apply(2, Proposal{Op: "install", Principal: "person", At: 1, Command: instanceCmd(m, "x", "g")}); got.Code != CodeOK {
		t.Fatal(got)
	}
	for name, replica := range map[string]*Machine{"applied": m, "frozen": m.Freeze()} {
		replica.Reconcile(3)
		if got, _, _ := replica.Op("device", "run", 1); got.Status != Pending {
			t.Fatal(name, "lost a running call within its term", got)
		}
	}
}

// A person's confirmation of a recovery outlives a change of leader.
func TestConfirmationOutlivesALeader(t *testing.T) {
	m := NewMachine(epoch1)
	if err := m.Recover(consensus.Epoch{N: 2, Node: 1}, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	m.Reconcile(1)
	b, err := json.Marshal(Confirmation{Epoch: m.Epoch, Document: m.DocumentDigest(), Permanent: true, MissingResolved: true, LossAccepted: true})
	if err != nil {
		t.Fatal(err)
	}
	m.Reconcile(2)
	m.Skip(2)
	p := Proposal{Op: "confirm", Principal: "person", VerifiedDevice: "person", At: 1, Command: Command{Kind: KindConfirm, Key: "recovery", Value: b}}
	if got := m.Apply(3, p); got.Code != CodeOK || m.Recovering() {
		t.Fatal("a new leader refused the confirmation", got)
	}
}

// A call the old epoch left running is uncertain in the recovered one, even
// when the new log reaches the same term.
func TestRecoveryMakesRunningCallsUncertain(t *testing.T) {
	m := NewMachine(epoch1)
	m.Reconcile(1)
	m.Apply(1, dispatch("run"))
	if err := m.Recover(consensus.Epoch{N: 2, Node: 1}, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	m.Reconcile(1)
	if got, _, _ := m.Op("device", "run", 1); got.Status != Unknown {
		t.Fatal("a call of the old epoch still counts as running", got)
	}
}

// Until a recovery is confirmed no call starts, but one that was running
// can be acknowledged.
func TestRecoveryAdmitsNoNewCall(t *testing.T) {
	m := NewMachine(epoch1)
	m.Reconcile(1)
	m.Apply(1, dispatch("lost"))
	m.Reconcile(2)
	lost := m.ledger.entries[opKey{"device", "lost"}]
	if err := m.Recover(consensus.Epoch{N: 2, Node: 1}, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	if got := m.Apply(2, dispatch("new")); got.Code != CodeReserved {
		t.Fatal("dispatched before the recovery was confirmed", got)
	}
	ack := Proposal{Principal: "device", Op: "ack", At: 2, Command: Command{Kind: KindAck, Actor: "person", Key: "lost", Generation: lost.Generation, IfRevision: lost.Result.Revision}}
	if got := m.Apply(3, ack); got.Code != CodeOK {
		t.Fatal(got)
	}
	m.recovery.Recovering = false
	if got := m.Apply(4, dispatch("new")); got.Status != Pending {
		t.Fatal("the refusal outlived the recovery", got)
	}
}

// A recovered machine that just fits still does once its log has moved the
// term, index and clock as far as they go, so what a Node stores it can load.
func TestRecoveredMachineAtItsLimitStillLoads(t *testing.T) {
	recovered := func(size int) *Machine {
		m := NewMachine(epoch1)
		if err := m.Recover(consensus.Epoch{N: 2, Node: 1}, [32]byte{1}); err != nil {
			t.Fatal(err)
		}
		m.recovery.Suspended[strings.Repeat("x", size)] = Revision{}
		return m
	}
	over := sort.Search(2<<20, func(size int) bool { return recovered(size).Encode() == nil })
	if over == 0 || over == 2<<20 {
		t.Fatal("scenario", over)
	}
	m := recovered(over - 1)
	m.Reconcile(math.MaxUint64)
	m.Skip(math.MaxUint64)
	m.ledger.clock = math.MaxInt64
	back, err := DecodeMachine(m.Encode())
	if err != nil {
		t.Fatal("the snapshot no longer fits", err)
	}
	store := rows{}
	if err := m.Save(store); err != nil {
		t.Fatal(err)
	}
	loaded, ok, err := LoadMachine(store)
	if err != nil || !ok {
		t.Fatal("cannot load what was stored", err)
	}
	if back.Hash() != m.Hash() || loaded.Hash() != m.Hash() {
		t.Fatal("the state changed")
	}
}
