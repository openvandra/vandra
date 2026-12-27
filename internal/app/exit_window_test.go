package app

import (
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A model's window, as the lender's agent reported it answering a turn,
// reaches a borrowing Node with the Exit's listing: a session there that
// picks the model is given it before any answer of its own, and one whose
// model's window is not known is given none. The lender lists only the
// windows of what it lends.
func TestExitListsItsModelsWindowsForBorrowersToCompactWithin(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.waitBridges()
	asking.stop()
	p := addRouterExit(t, f, asking)
	var got exitAnswer
	turn := exitTurn("hello")
	turn.Model = "synthetic-model"
	if err := asking.app.answerBridge(asking.ctx, p, "", turn, got.send); err != nil {
		t.Fatal(err)
	}
	unlent := uri.NewID().String()
	f.app.engineWindows.Learn("gate", unlent, "synthetic-model", 99)
	if err := asking.app.refreshExitEngines(asking.ctx, p.ExitId); err != nil {
		t.Fatal(err)
	}
	// Nothing this Node heard itself: only the listing.
	asking.app.mu.Lock()
	asking.app.bridgeWindows = nil
	asking.app.mu.Unlock()
	window := func(model string) int64 {
		t.Helper()
		var seen *Provider
		if err := asking.srv.Update(asking.ctx, func(tx state.Tx) (err error) {
			seen, _, err = asking.app.provider(tx, &apppb.Session{Id: sidA, Agent: "gate", Provider: p.Id, Model: model})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return seen.ContextWindow
	}
	if n := window("synthetic-model"); n != engineWindow {
		t.Fatalf("picked model's window %d", n)
	}
	asking.app.learnBridgeWindow(p.Id, "synthetic-model", engineWindow/2)
	if n := window("synthetic-model"); n != engineWindow {
		t.Fatalf("earlier bridge answer overrode the Exit listing: %d", n)
	}
	if n := window("claude-x"); n != 0 {
		t.Fatalf("a model never answered was given window %d", n)
	}
	var rec *apppb.ExitEngines
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) (err error) { rec, err = loadExitOffer(tx, p.ExitId); return err }); err != nil {
		t.Fatal(err)
	}
	b, _ := proto.Marshal(rec)
	if len(rec.GetEngines().GetEngines()) != 1 || len(rec.Engines.Engines[0].Windows) != 1 || strings.Contains(string(b), unlent) {
		t.Fatalf("listed windows %v", rec.GetEngines().GetEngines())
	}
}
