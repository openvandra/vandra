package app

import (
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

// What an Exit says of plans it does not lend, or of agents that do not
// lend them, is not taken; the listing itself still is.
func TestBorrowerTakesOnlyLimitsOfWhatTheExitLends(t *testing.T) {
	acct := uri.NewID().String()
	listed := &apppb.Engines{
		Engines: []*apppb.Engine{{Agent: "gate", Own: true, Providers: []*apppb.EngineProvider{
			{Id: acct, Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT},
		}}},
		Limits: []*apppb.ProviderLimits{
			{Provider: "home:gate", Windows: []*apppb.LimitWindow{syntheticWindow("five", "gate")}},
			{Provider: "home:spy", Windows: []*apppb.LimitWindow{syntheticWindow("five", "spy")}},
			{Provider: acct, Windows: []*apppb.LimitWindow{syntheticWindow("five", "spy")}},
			{Provider: "home:gate", Windows: []*apppb.LimitWindow{syntheticWindow("week", "gate")}},
		},
	}
	got, err := checkExitEngines(listed, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Engines) != 1 || len(got.Limits) != 1 || got.Limits[0].Provider != "home:gate" || got.Limits[0].Windows[0].Id != "five" {
		t.Fatalf("taken: %v", got)
	}
	listed.Engines[0].Providers[0].Kind = apppb.ProviderKind_PROVIDER_KIND_BRIDGE
	if _, err := checkExitEngines(listed, time.Now()); err == nil {
		t.Fatal("an Exit lending a bridge was taken")
	}
}

// One Node asks an Exit for the Network: none while the shared listing is
// fresh, the first in order once it is stale, the next only if the
// first's attempt has not reached it, and one whose own turn found the
// Exit failing at once.
func TestExitListingIsDueOnceForTheNetwork(t *testing.T) {
	now := time.Now()
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	born := now.Add(-time.Hour)
	fresh := &apppb.ExitEngines{FetchedMs: ms(-time.Minute), TriedMs: ms(-time.Minute)}
	stale := &apppb.ExitEngines{FetchedMs: ms(-exitOfferFresh - time.Second), TriedMs: ms(-exitOfferFresh - time.Second)}
	claimed := &apppb.ExitEngines{FetchedMs: stale.FetchedMs, TriedMs: ms(-time.Second)}
	for _, c := range []struct {
		name   string
		rec    *apppb.ExitEngines
		nudged time.Time
		rank   int
		want   bool
	}{
		{"fresh", fresh, time.Time{}, 0, false},
		{"missing", &apppb.ExitEngines{}, time.Time{}, 0, true},
		{"stale, first", stale, time.Time{}, 0, true},
		{"stale, second", stale, time.Time{}, 1, false},
		{"claimed by another", claimed, time.Time{}, 0, false},
		{"found failing", fresh, now, 3, true},
		{"failing, already being asked", claimed, now.Add(-time.Minute), 0, false},
	} {
		if got := exitDue(c.rec, born, c.nudged, c.rank, now); got != c.want {
			t.Errorf("%s: due %v, want %v", c.name, got, c.want)
		}
	}
}

// A Node asks a stale Exit once and tells the Network it does; a listing
// another Node already has, shared to it, leaves the Exit unasked.
func TestStaleExitListingIsAskedOnce(t *testing.T) {
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	if asking.app.claimExitListing(asking.ctx, p.ExitId) {
		t.Fatal("a fresh listing was asked for again")
	}
	setRecord := func(fetched, tried time.Time) {
		t.Helper()
		if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error {
			rec, err := loadExitOffer(tx, p.ExitId)
			if err != nil {
				return err
			}
			rec.FetchedMs, rec.TriedMs = fetched.UnixMilli(), tried.UnixMilli()
			return putMessage(tx, exitOffers, p.ExitId, rec)
		}); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-exitOfferFresh - time.Minute)
	setRecord(old, old)
	if !asking.app.claimExitListing(asking.ctx, p.ExitId) || asking.app.claimExitListing(asking.ctx, p.ExitId) {
		t.Fatal("a stale listing was not claimed exactly once")
	}
	setRecord(old, old)
	// Another Node's newer listing arrives with the Exit.
	var theirs *apppb.ExitEngines
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) (err error) {
		theirs, err = loadExitOffer(tx, p.ExitId)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	theirs.FetchedMs, theirs.TriedMs = time.Now().UnixMilli(), time.Now().UnixMilli()
	if _, err := checkSharedExitOffer(p.ExitId, theirs, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := asking.srv.Update(asking.ctx, func(tx state.Tx) error { return mergeExitOffer(tx, theirs) }); err != nil {
		t.Fatal(err)
	}
	if asking.app.claimExitListing(asking.ctx, p.ExitId) {
		t.Fatal("asked an Exit another Node had just listed")
	}
	if asking.app.cachedExitEngines(asking.ctx, p.ExitId) == nil {
		t.Fatal("the shared listing is not routed to")
	}
}

func TestEngineProtectionIsInformational(t *testing.T) {
	in := &apppb.Engines{Engines: []*apppb.Engine{{Agent: "older"}, {Agent: "standard", Protection: apppb.EngineProtection_ENGINE_PROTECTION_STANDARD}, {Agent: "future", Protection: 99}}}
	out, err := checkExitEngines(in, time.Now())
	if err != nil || len(out.Engines) != 3 || out.Engines[0].Protection != 0 || out.Engines[1].Protection != apppb.EngineProtection_ENGINE_PROTECTION_STANDARD {
		t.Fatal("incompatible engine report")
	}
}
