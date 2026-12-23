package app

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Install the synthetic destination after the background scanner has stopped.
func rebaseHead(t *testing.T, f *fixture, epoch, prev []byte, shift uint64) transcriptHead {
	t.Helper()
	x, err := f.app.transcripts.index(f.ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	x.epoch, x.prev, x.base = epoch, prev, shift
	return f.app.transcripts.heads()[sid]
}

// The records of a session's turns, its own and those found, move to the
// epoch its transcript's tail was found again under, shifted on, and the
// scan goes on where it was; records under another epoch stay.
func TestTurnsMoveToTheEpochOfATailFoundAgain(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.stop()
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
	h := rebaseHead(t, f, e2, e1, 100)
	if err := f.app.rebaseTurns(f.ctx, sid, h, k); err != nil {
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
	f.stop()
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
	h := rebaseHead(t, f, e2, e1, 1<<20)
	if err := f.app.rebaseTurns(f.ctx, sid, h, k); err != nil {
		t.Fatal(err)
	}
	if found, under2 := count(); found != n || under2 != n {
		t.Fatalf("after moving: %d turns, %d under the new epoch", found, under2)
	}
	if err := f.app.dropExternal(f.ctx, sid, h); err != nil {
		t.Fatal(err)
	}
	if found, _ := count(); found != 0 {
		t.Fatalf("%d found turns left", found)
	}
}

func TestStaleHeadCannotDropFoundTurns(t *testing.T) {
	for _, change := range []string{"bind", "rewrite", "forget"} {
		t.Run(change, func(t *testing.T) {
			f := newFixture(t)
			create(f)
			f.stop()
			tr := f.app.transcripts
			ref := SessionRef{ID: sid}
			if err := f.agent.write(ref, "user", "old", "old"); err != nil {
				t.Fatal(err)
			}
			if err := tr.warm(f.ctx, sid); err != nil {
				t.Fatal(err)
			}
			h := tr.heads()[sid]
			found := &apppb.Turn{Id: externalID(7), Start: 7, Epoch: []byte("current"), External: true}
			if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
				if change == "bind" {
					// The native id has committed but Bind has yet to forget the index.
					s, err := loadSession(tx, sid)
					if err != nil {
						return err
					}
					s.Native = "new"
					if err := saveSession(tx, s); err != nil {
						return err
					}
				}
				if err := saveTurn(tx, sid, found); err != nil {
					return err
				}
				return saveScan(tx, sid, &apppb.TurnScan{Epoch: found.Epoch, Owner: found.Id, Scanned: 8})
			}); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "rewrite":
				if err := os.Truncate(f.agent.TranscriptPath(ref), 0); err != nil {
					t.Fatal(err)
				}
			case "forget":
				tr.forget(sid)
			}
			err := f.app.scanTurns(f.ctx, sid, h, tr.snapshot(), map[string]*scanning{})
			if !errors.Is(err, errStaleHead) {
				t.Fatalf("stale scan: %v", err)
			}
			if !proto.Equal(readAllTurns(t, f, sid)[found.Id], found) || readTurnScanState(t, f, sid).GetOwner() != found.Id {
				t.Fatal("stale scan discarded the current turn")
			}
		})
	}
}
