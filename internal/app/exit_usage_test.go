package app

import (
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"math"
	"testing"
)

func TestExitUsageSaturates(t *testing.T) {
	f := exitHost(t)
	_, _, peer := f.redeem(t)
	f.change(t, peer, func(g *apppb.ExitGrant) {
		g.Turns = math.MaxUint64 - 1
		g.InputTokens = math.MaxInt64 - 1
		g.OutputTokens = math.MaxInt64 - 1
	})
	for _, usage := range []*apppb.BridgeUsage{{Input: 1, Output: 1}, {Input: math.MaxInt64, Output: math.MaxInt64}, {Input: -1, Output: -1}} {
		_, finish, err := (exitAdapter{f.app}).Begin(f.ctx, peer, &apppb.EngineOpen{Agent: "gate"})
		if err != nil {
			t.Fatal(err)
		}
		finish(usage)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		g, _, err := loadExitGrant(tx, hexShare(peer.Guest.Share))
		if err != nil {
			return err
		}
		if g.Turns != math.MaxUint64 || g.InputTokens != math.MaxInt64 || g.OutputTokens != math.MaxInt64 {
			t.Fatalf("usage wrapped: %v", g)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
