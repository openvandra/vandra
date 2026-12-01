package app

import (
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

const movedPID = "bbbbbbbbbbbbbbbbbbbbbbbbba"

func TestProviderMoveKeepsDestinationSessionsWorking(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint())
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: t.TempDir(), Provider: pid})
	moved := localEndpoint()
	moved.Id, moved.MovedFrom = movedPID, pid
	f.must("provider.save", moved)
	if f.session(sid).GetProvider() != movedPID {
		t.Fatal("move did not repoint the destination session")
	}
	// A session brought over later still names the former provider.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		s.Provider = pid
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: f.providerRevision(pid)})
	f.must("session.send", send("continue after move"))
	f.started("continue after move")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetProvider() != movedPID {
		t.Fatal("turn did not resolve and retain the move")
	}
	equal(t, f.agent.providers, movedPID+":https://relay.example/v1:"+secret)
	f.must("provider.delete", &apppb.DeleteProvider{Id: movedPID, Expected: f.providerRevision(movedPID)})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		moves, err := loadProviderMoves(tx)
		if err != nil {
			return err
		}
		if len(moves.GetDestinations()) != 0 {
			t.Fatal("removed provider kept its aliases")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestProviderMoveRefusesAnInaccessibleSourceAndBoundsAliases(t *testing.T) {
	f := newProvidedFixture(t)
	moved := localEndpoint()
	moved.Id, moved.MovedFrom = movedPID, pid
	f.reject("not_found", "provider.save", moved)
	if f.holds(movedPID) {
		t.Fatal("rejected mapping saved a provider or key")
	}
	f.must("provider.save", endpoint())
	aliases := map[string]string{}
	for i := 0; i < maxProviderMoves; i++ {
		id := uri.ID{byte(i), byte(i >> 8)}
		aliases[id.String()] = pid
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, providerMoves, providerMoves, &apppb.ProviderMoves{Destinations: aliases})
	}); err != nil {
		t.Fatal(err)
	}
	f.reject("invalid", "provider.save", moved)
	if f.holds(movedPID) {
		t.Fatal("full mapping saved a provider or key")
	}
}

func TestDistinctMovedCopiesSurviveThirdNodeSync(t *testing.T) {
	for _, offline := range []bool{false, true} {
		name := "replicated withdrawal"
		if offline {
			name = "offline shared copy"
		}
		t.Run(name, func(t *testing.T) {
			a, b, c := newProvidedFixture(t), newProvidedFixture(t), newProvidedFixture(t)
			a.must("provider.save", endpoint())
			before := &apppb.SharedProvider{Provider: a.providerRow(), Secret: secret}
			if err := c.srv.Update(c.ctx, func(tx state.Tx) error { return c.app.takeProvider(tx, before) }); err != nil {
				t.Fatal(err)
			}
			future := time.Now().Add(time.Hour).UnixMilli()
			a.saveAt(localEndpoint(), time.UnixMilli(future))
			if !offline {
				if err := c.srv.Update(c.ctx, func(tx state.Tx) error { return c.app.takeRemoved(tx, pid, future) }); err != nil {
					t.Fatal(err)
				}
			}
			moved := localEndpoint()
			moved.Id = movedPID
			moved.MoveSource = &apppb.ProviderMoveSource{Node: "00000000000000000000000000000001", Id: pid, Revision: a.providerRevision(pid)}
			b.must("provider.save", moved)
			// A partial move becomes shared on B before source cleanup completes.
			shared := endpoint()
			shared.Id = movedPID
			b.must("provider.save", shared)
			a.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: a.providerRevision(pid)})
			if offline {
				if err := a.srv.Update(a.ctx, func(tx state.Tx) error { return a.app.takeProvider(tx, before) }); err != nil {
					t.Fatal(err)
				}
				if a.holds(pid) {
					t.Fatal("offline source row and key came back")
				}
			}
			for _, dest := range []*fixture{a, b, c} {
				if err := dest.srv.Update(dest.ctx, func(tx state.Tx) error {
					if err := dest.app.takeRemoved(tx, pid, future); err != nil {
						return err
					}
					return dest.app.takeProvider(tx, &apppb.SharedProvider{Provider: b.storedProvider(movedPID), Secret: secret})
				}); err != nil {
					t.Fatal(err)
				}
			}
			for _, dest := range []*fixture{a, b, c} {
				if dest.holds(pid) || dest.heldKey(movedPID) != secret || dest.storedProvider(movedPID).GetLocal() {
					t.Fatal("old identity survived or damaged the shared destination")
				}
			}
			if b.storedProvider(movedPID).GetMoveSource().GetId() != pid {
				t.Fatal("partial move lost its source identity")
			}
			if !proto.Equal(b.storedProvider(movedPID).GetTarget(), shared.GetTarget()) {
				t.Fatal("shared destination changed")
			}
		})
	}
}

func TestProviderUpdateRefusesASuppliedMoveSource(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint())
	before := f.providerRow()
	update := endpoint()
	update.Secret = "synthetic-replacement-key"
	update.MoveSource = &apppb.ProviderMoveSource{Node: "00000000000000000000000000000001", Id: movedPID, Revision: f.providerRevision(pid)}
	f.reject("invalid", "provider.save", update)
	if !proto.Equal(before, f.providerRow()) || f.heldKey(pid) != secret {
		t.Fatal("rejected dependency changed the existing provider or its key")
	}
}
