package app

import (
	"context"
	"errors"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// exitDiscoveryTTL is how long a listing is routed to.
	exitDiscoveryTTL = 5 * time.Minute
	// exitOfferFresh is how long a listing is not asked for again.
	exitOfferFresh = 2 * time.Minute
	// exitTryHold is how long the others leave an Exit to the Node that
	// set out to ask it, and how long after a failed attempt the next is.
	exitTryHold = time.Minute
	// exitRankStagger is how much longer each Node in an Exit's order
	// waits than the one before it, so that the first's attempt reaches
	// the others before they would make theirs. Past maxExitRank, all
	// wait alike.
	exitRankStagger = 30 * time.Second
	maxExitRank     = 8
	// exitListTimeout bounds one listing, connecting included: a slow
	// link takes seconds to connect.
	exitListTimeout = 20 * time.Second
)

// exitDiscoveryEntry is this Node's own view of an Exit, which the
// Network's shared listing does not carry.
type exitDiscoveryEntry struct {
	// invalid is when this Node last found the Exit failing: a listing
	// asked for before is not routed to from here.
	invalid time.Time
	// failed is a listing failure, distinct from routing invalidation.
	failed time.Time
	// nudged is when this Node last needed a newer listing at once.
	nudged time.Time
	// via is the relay the last connection went through; empty if direct.
	via string
}

type exitDiscovery struct {
	mu      sync.Mutex
	entries map[string]exitDiscoveryEntry
	slots   chan struct{}
	refresh chan string
	wake    chan struct{}
}

// cachedExitEngines is Exit id's listing while it is routed to: fresh,
// and not asked for before this Node last found the Exit failing.
func (a *App) cachedExitEngines(ctx context.Context, id string) *apppb.Engines {
	if a.exitOff.Load() {
		return nil
	}
	var e *apppb.Exit
	var rec *apppb.ExitEngines
	if err := a.update(ctx, func(tx state.Tx) error {
		var err error
		if e, err = loadExit(tx, id); err != nil {
			return err
		}
		rec, err = loadExitOffer(tx, id)
		return err
	}); err != nil || e.Removed || rec.GetEngines() == nil {
		return nil
	}
	if _, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), time.Now(), Domain); err != nil {
		return nil
	}
	fetched := time.UnixMilli(rec.FetchedMs)
	if time.Since(fetched) >= exitDiscoveryTTL || !fetched.After(a.exitEntry(id).invalid) {
		return nil
	}
	return rec.Engines
}

func (a *App) exitEntry(id string) exitDiscoveryEntry {
	d := &a.exitDiscovery
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.entries[id]
}

// changeExitEntry changes this Node's view of Exit id; the views stay
// bounded as Exits are added and removed between the loop's prunings.
func (a *App) changeExitEntry(id string, change func(*exitDiscoveryEntry)) {
	d := &a.exitDiscovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.entries == nil {
		d.entries = make(map[string]exitDiscoveryEntry)
	}
	c, ok := d.entries[id]
	if !ok && len(d.entries) >= maxExits {
		for old := range d.entries {
			delete(d.entries, old)
			break
		}
	}
	change(&c)
	d.entries[id] = c
}

// exitFailing stops routing to Exit id on a listing asked for before now.
func (a *App) exitFailing(id string) {
	now := time.Now()
	a.changeExitEntry(id, func(c *exitDiscoveryEntry) { c.invalid, c.failed = now, now })
}

// invalidateExitDiscovery stops routing to Exit id on its listing, and
// has it listed again soon.
func (a *App) invalidateExitDiscovery(id string) {
	now := time.Now()
	a.changeExitEntry(id, func(c *exitDiscoveryEntry) { c.invalid, c.nudged = now, now })
	a.askExitModels(id)
}

// askExitModels has Exit id listed again soon, without waiting for it,
// unless another Node is already asking.
func (a *App) askExitModels(id string) {
	now := time.Now()
	a.changeExitEntry(id, func(c *exitDiscoveryEntry) { c.nudged = now })
	d := &a.exitDiscovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refresh != nil {
		select {
		case d.refresh <- id:
		default:
		}
	}
}

// noteExitVia records the path the last connection to Exit id took.
func (a *App) noteExitVia(id, via string) {
	a.changeExitEntry(id, func(c *exitDiscoveryEntry) { c.via = via })
}

// exitDue says whether this Node, rank-th in Exit's order for rec,
// asks the Exit now: once no listing is fresh, or none is newer than
// this Node's need (nudged), unless another attempt still has its time.
// born is when the Exit was added, from when one never listed is due.
func exitDue(rec *apppb.ExitEngines, born, nudged time.Time, rank int, now time.Time) bool {
	tried := time.UnixMilli(rec.GetTriedMs())
	pending := rec.GetTriedMs() > rec.GetFetchedMs()
	if pending && now.Before(tried.Add(exitTryHold)) && !nudged.After(tried) {
		return false
	}
	if !nudged.IsZero() && nudged.UnixMilli() >= rec.GetFetchedMs() && nudged.After(tried) {
		return true
	}
	stale := born
	if rec.GetFetchedMs() > 0 {
		stale = time.UnixMilli(rec.FetchedMs).Add(exitOfferFresh)
	}
	if pending && tried.Add(exitTryHold).After(stale) {
		stale = tried.Add(exitTryHold)
	}
	return !now.Before(stale.Add(time.Duration(min(rank, maxExitRank)) * exitRankStagger))
}

// claimExitListing says whether this Node asks Exit id now, and if so
// tells the Network it does.
func (a *App) claimExitListing(ctx context.Context, id string) bool {
	self, others := "", []string(nil)
	if a.Nodes != nil {
		_, node := a.Nodes.Self()
		self = node.String()
		for _, n := range a.Nodes.Others() {
			others = append(others, n.ID.String())
		}
	}
	nudged := a.exitEntry(id).nudged
	claimed := false
	err := a.update(ctx, func(tx state.Tx) error {
		e, err := loadExit(tx, id)
		if err != nil || e.Removed {
			return err
		}
		rec, err := loadExitOffer(tx, id)
		if err != nil {
			return err
		}
		if rec == nil {
			rec = &apppb.ExitEngines{ExitId: id}
		}
		// The order changes with each attempt, so that a Node that cannot
		// reach the Exit is not always the first to try.
		rank := exitRank(id+"/"+time.UnixMilli(rec.TriedMs).String(), self, others)
		now := time.Now()
		if !exitDue(rec, time.UnixMilli(e.ChangedMs), nudged, rank, now) {
			return nil
		}
		claimed = true
		rec.TriedMs = now.UnixMilli()
		return putMessage(tx, exitOffers, id, rec)
	})
	return err == nil && claimed
}

// refreshExitEngines asks Exit id what it lends, and keeps it for the
// Network.
func (a *App) refreshExitEngines(ctx context.Context, id string) error {
	if a.exitOff.Load() {
		return exitUnavailable()
	}
	ctx, cancel := context.WithTimeout(ctx, exitListTimeout)
	defer cancel()
	var e *apppb.Exit
	if err := a.update(ctx, func(tx state.Tx) error { var err error; e, err = loadExit(tx, id); return err }); err != nil {
		return err
	}
	if e.Removed {
		return forbidden()
	}
	d := &a.exitDiscovery
	d.mu.Lock()
	if d.slots == nil {
		d.slots = make(chan struct{}, 3)
	}
	slots := d.slots
	d.mu.Unlock()
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-slots }()
	asked := time.Now()
	var engines *apppb.Engines
	var err error
	for attempt := range 2 {
		lease, lerr := a.acquireExit(ctx, id)
		if lerr != nil {
			err = lerr
			break
		}
		var b []byte
		b, err = lease.client.Query(ctx, enginesQuery, nil)
		if err == nil {
			a.renewExitShare(ctx, lease.client, e)
			lease.release()
			listed := &apppb.Engines{}
			if len(b) > maxExitListing || proto.Unmarshal(b, listed) != nil {
				err = invalid("invalid Exit engines")
			}
			if err == nil {
				engines, err = checkExitEngines(listed, time.Now())
			}
			break
		}
		var failure *state.Failure
		retryable := ctx.Err() == nil && (!errors.As(err, &failure) || failure.Code == "forbidden")
		reused := lease.reused
		if retryable {
			lease.evict()
		}
		lease.release()
		if attempt == 0 && reused && retryable {
			continue
		}
		break
	}
	a.recordExitGrantState(ctx, e, err)
	if err != nil {
		a.exitFailing(id)
		return err
	}
	return a.keepExitOffer(ctx, id, engines, asked)
}

// keepExitOffer keeps engines as Exit id listed them when asked, unless
// a listing asked for later is kept already.
func (a *App) keepExitOffer(ctx context.Context, id string, engines *apppb.Engines, asked time.Time) error {
	return a.update(ctx, func(tx state.Tx) error {
		if e, err := loadExit(tx, id); err != nil || e.Removed {
			return err
		}
		return mergeExitOffer(tx, &apppb.ExitEngines{ExitId: id, Engines: engines, FetchedMs: asked.UnixMilli(), TriedMs: asked.UnixMilli()})
	})
}
