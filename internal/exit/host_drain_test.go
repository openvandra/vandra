package exit

import (
	"encoding/hex"
	"errors"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// Draining for an update refuses new runs as busy, so that borrowers try
// again, lets those running finish, and says when none is left.
func TestDrainingExitRefusesNewRunsAndCountsRunning(t *testing.T) {
	h, err := OpenHost(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	caller := [32]byte{9}
	g := &apppb.ExitGrant{Id: make([]byte, 16), Label: "synthetic", Entries: []*apppb.ExitEntry{{Agent: "gate"}}, ExpiresMs: NoExpiry, Caller: caller[:]}
	g.Id[0] = 1
	h.records[hex.EncodeToString(g.Id)] = &hostGrant{Grant: g, Spent: true}
	peer := keywire.Peer{Role: keywire.RoleGuest, Key: keywire.Key(caller), Guest: &keywire.GuestPeer{Anonymous: true, Share: [16]byte(g.Id), Grant: []byte(GrantMarker)}}
	open := &apppb.EngineOpen{Agent: "gate"}
	_, finish, err := h.Begin(t.Context(), peer, open)
	if err != nil {
		t.Fatal(err)
	}
	if n := h.Drain(); n != 1 {
		t.Fatalf("running while draining: %d", n)
	}
	var busy *state.Rejection
	if _, _, err := h.Begin(t.Context(), peer, open); !errors.As(err, &busy) || busy.Code != "busy" {
		t.Fatalf("a new run while draining: %v", err)
	}
	finish(&apppb.BridgeUsage{})
	if n := h.Drain(); n != 0 {
		t.Fatalf("running once finished: %d", n)
	}
	h.Resume()
	ctx, finish, err := h.Begin(t.Context(), peer, open)
	if err != nil {
		t.Fatalf("a run after resuming: %v", err)
	}
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("a run of a grant with no expiry has a deadline")
	}
	finish(nil)
	// A late resume of a cancelled update cannot reopen a stopping host.
	h.StopTurns()
	h.Resume()
	if _, _, err := h.Begin(t.Context(), peer, open); !errors.As(err, &busy) || busy.Code != "busy" {
		t.Fatalf("a new run after shutdown: %v", err)
	}
}
