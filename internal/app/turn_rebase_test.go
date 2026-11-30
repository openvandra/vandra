package app

import (
	"bytes"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// The records of a session's turns, its own and those found, move to the
// epoch its transcript's tail was found again under, shifted on, and the
// scan goes on where it was; records under another epoch stay.
func TestTurnsMoveToTheEpochOfATailFoundAgain(t *testing.T) {
	f := newFixture(t)
	create(f)
	e1, e2, other := []byte("e1"), []byte("e2"), []byte("other")
	end := uint64(9)
	own := &apppb.Turn{Id: turnID(1), Epoch: e1, Start: 5, End: &end}
	found := &apppb.Turn{Id: externalID(12), Epoch: e1, Start: 12, External: true}
	stale := &apppb.Turn{Id: turnID(2), Epoch: other, Start: 3}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for _, r := range []*apppb.Turn{own, found, stale} {
			if err := saveTurn(tx, sid, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	k := &scanning{state: &apppb.TurnScan{Epoch: e1, Scanned: 20, Owner: found.GetId()}, turns: nodeTurnLog{node: map[string]nodeTurn{}}}
	if err := f.app.rebaseTurns(f.ctx, sid, transcriptHead{epoch: e2, prev: e1, shift: 100}, k); err != nil {
		t.Fatal(err)
	}
	got := map[string]*apppb.Turn{}
	page, err := f.srv.Read(f.ctx, turnsOf(sid), 0, 64, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Rows {
		r := &apppb.Turn{}
		if !e.Deleted && proto.Unmarshal(e.Data, r) == nil {
			got[e.ID] = r
		}
	}
	if r := got[turnID(1)]; !bytes.Equal(r.GetEpoch(), e2) || r.GetStart() != 105 || r.GetEnd() != 109 {
		t.Fatalf("own turn %v", r)
	}
	if r := got[externalID(112)]; !bytes.Equal(r.GetEpoch(), e2) || r.GetStart() != 112 || got[externalID(12)] != nil {
		t.Fatalf("found turn %v, %d turns", r, len(got))
	}
	if r := got[turnID(2)]; !bytes.Equal(r.GetEpoch(), other) || r.GetStart() != 3 {
		t.Fatalf("turn under another epoch %v", r)
	}
	if s := k.state; !bytes.Equal(s.GetEpoch(), e2) || s.GetScanned() != 120 || s.GetOwner() != externalID(112) || k.owner.GetStart() != 112 {
		t.Fatalf("scan %v owner %v", s, k.owner)
	}
}

// A transcript with more turns found than a transaction writes rows has
// them moved and dropped all the same, rather than failing every pass.
func TestManyFoundTurnsMoveAndGo(t *testing.T) {
	f := newFixture(t)
	create(f)
	e1, e2 := []byte("e1"), []byte("e2")
	const n = 5000
	for from := 0; from < n; from += 1000 {
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			for i := from; i < from+1000; i++ {
				if err := saveTurn(tx, sid, &apppb.Turn{Id: externalID(uint64(i)), Epoch: e1, Start: uint64(i), External: true}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	count := func() (found, under2 int) {
		for after := uint64(0); ; {
			page, err := f.srv.Read(f.ctx, turnsOf(sid), after, 1024, 4<<20)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range page.Rows {
				after = e.Version
				r := &apppb.Turn{}
				if !e.Deleted && proto.Unmarshal(e.Data, r) == nil {
					found++
					if bytes.Equal(r.GetEpoch(), e2) {
						under2++
					}
				}
			}
			if !page.More {
				return
			}
		}
	}
	k := &scanning{state: &apppb.TurnScan{Epoch: e1, Scanned: n}, turns: nodeTurnLog{node: map[string]nodeTurn{}}}
	if err := f.app.rebaseTurns(f.ctx, sid, transcriptHead{epoch: e2, prev: e1, shift: 1 << 20}, k); err != nil {
		t.Fatal(err)
	}
	if found, under2 := count(); found != n || under2 != n {
		t.Fatalf("after moving: %d turns, %d under the new epoch", found, under2)
	}
	if err := f.app.dropExternal(f.ctx, sid); err != nil {
		t.Fatal(err)
	}
	if found, _ := count(); found != 0 {
		t.Fatalf("%d found turns left", found)
	}
}
