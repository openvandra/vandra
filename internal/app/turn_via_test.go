package app

import (
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (f *fixture) turnAt(session, id string) *apppb.Turn {
	f.t.Helper()
	var r *apppb.Turn
	if err := f.srv.Update(f.ctx, func(tx state.Tx) (err error) {
		r, _, err = loadTurn(tx, session, id)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return r
}

// A turn keeps where its model requests left from as it started: a
// bridge's Node and agent, or nothing from this Node's, whatever the
// session goes through later.
func TestATurnKeepsWhereItsModelRequestsLeftFrom(t *testing.T) {
	f, _ := newBridgedFixture(t)
	f.send(sidA, "hello")
	f.waitIdle(sidA)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidA)
		if err != nil {
			return err
		}
		s.Provider, s.Model = pid, "net-model"
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.send(sidA, "hello again")
	f.waitIdle(sidA)
	want := &apppb.TurnVia{Node: keywire.NodeID{7}.String(), Agent: "gate", Model: "there-model"}
	if got := f.turnAt(sidA, turnID(1)).GetVia(); !proto.Equal(got, want) {
		t.Fatalf("the bridged turn says %v, not %v", got, want)
	}
	if got := f.turnAt(sidA, turnID(2)).GetVia(); got != nil {
		t.Fatalf("a turn through this Node's provider says %v", got)
	}
}

// A guest is not told which of the Network's Nodes answered.
func TestAGuestIsNotToldWhereATurnsRequestsLeftFrom(t *testing.T) {
	r := &apppb.Turn{Id: "t", Via: &apppb.TurnVia{Node: keywire.NodeID{7}.String(), Agent: "gate"}}
	if got := guestTurn(r, 0); got.GetVia() != nil {
		t.Fatalf("a guest is told %v", got.GetVia())
	}
}
