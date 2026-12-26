package node

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

// One pairing link and one handoff link work at a time, as each opened
// replaces the one before; so opening the pairing dialog again and again
// never runs out of invites.
func TestPairingHubKeepsOneInviteOfEachKind(t *testing.T) {
	h := newPairingHub(nil, nil, nil, slog.New(slog.DiscardHandler), func() {}, nil)
	ids := func() [][16]byte {
		var out [][16]byte
		for _, inv := range h.list() {
			out = append(out, inv.ID)
		}
		return out
	}
	var first keywire.Invite
	for i := range 2 * keywire.MaxInvites {
		inv, _, err := h.open(10 * time.Minute)
		if err != nil {
			t.Fatalf("invite %d: %v", i, err)
		}
		if i == 0 {
			first = inv
		}
	}
	hand, _, _, err := h.openHandoff()
	if err != nil {
		t.Fatal(err)
	}
	again, _, _, err := h.openHandoff()
	if err != nil {
		t.Fatal(err)
	}
	open := ids()
	if len(open) != 2 || slices.Contains(open, first.ID) || slices.Contains(open, hand.ID) || !slices.Contains(open, again.ID) {
		t.Fatalf("open invites %x", open)
	}
	if _, ok := h.handoffs[hand.ID]; ok {
		t.Fatal("a replaced handoff is still recorded")
	}
}
