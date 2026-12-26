package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// turnScans holds each session's TurnScan.
	turnScans = "turnscans"
	// scanPage and scanPages bound the items one pass reads of a session,
	// so that a long transcript read the first time does not hold up the
	// others: the next pass goes on.
	scanPage  = 256
	scanPages = 8
	// maxSeenUsage bounds the usage ids remembered of a turn: the agent writes
	// the same request again only close by.
	maxSeenUsage = 64
	// scanBatch bounds the turn records one transaction writes, well under
	// the rows a transaction may write.
	scanBatch = 1024
)

// externalID names the turn found starting at offset start.
func externalID(start uint64) string { return fmt.Sprintf("x%016x", start) }

// nodeTurn is what the scan needs of a turn this Node ran.
type nodeTurn struct {
	id         string
	epoch      []byte
	start      uint64
	end        *uint64
	unfinished bool
	// provider is the one it ran through and recorded how it was priced
	// as it started: how it is priced is resolved as it is read.
	provider string
	recorded turnPrice
}

// nodeTurnLog is what is known of the turns this Node ran of a session,
// by id, as read from its turns collection through version after.
type nodeTurnLog struct {
	node  map[string]nodeTurn
	after uint64
}

// scanning is what the scan loop keeps of one session between passes.
type scanning struct {
	state *apppb.TurnScan
	// owner is the record of the turn state.owner names, if one found.
	owner *apppb.Turn
	// steers says user messages within a turn this Node runs are its
	// own, as Codex and pi steer it, rather than turns of their own.
	steers bool
	// turns are those this Node ran.
	turns nodeTurnLog
	// calls are the requests found so far, for "model-calls".
	calls *modelCalls
	// reprice holds an in-progress rebuild of calls under new pricing,
	// without disturbing turn records or ownership.
	reprice *repricing
}

// repricing rebuilds a session's "model-calls" over [from, through) under
// pricing before replacing the saved rows atomically.
type repricing struct {
	epoch   []byte
	pricing []byte
	prices  priceSnapshot
	from    uint64
	through uint64
	calls   *modelCalls
}

// turnScanLoop keeps a record in turns/<session> of every turn of every
// indexed transcript that this Node did not run, until ctx ends.
func (a *App) turnScanLoop(ctx context.Context) {
	kept := map[string]*scanning{}
	t := time.NewTicker(elsewhereEvery)
	defer t.Stop()
	for {
		heads := a.transcripts.heads()
		for id := range kept {
			if _, ok := heads[id]; !ok {
				delete(kept, id)
			}
		}
		if len(heads) > 0 {
			book, err := a.loadPriceBook(ctx)
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("provider prices not read for turn scan", "error", err)
				}
			} else {
				a.priceBook.Store(book)
				prices := priceSnapshot{catalog: a.prices.Load(), book: book}
				for id, h := range heads {
					if err := a.scanTurns(ctx, id, h, prices, kept); err != nil {
						delete(kept, id)
						if ctx.Err() == nil && !isNotFound(err) && !errors.Is(err, errStaleHead) {
							slog.Warn("turns not found in a transcript", "error", err)
						}
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.scanPoke:
		}
	}
}

// pokeScan asks the scan loop to look again now.
func (a *App) pokeScan() {
	select {
	case a.scanPoke <- struct{}{}:
	default:
	}
}

var errStaleHead = errors.New("app: transcript changed during scan")

// Binding commits before it forgets the old index. Check both the committed
// source and the live index in each write, including batches before the first
// page read, which would otherwise drop turns on a stale epoch mismatch.
func (a *App) updateScan(ctx context.Context, id string, h transcriptHead, write func(state.Tx) error) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		x := h.index
		// A reader holding the index may itself be waiting for state.
		// Leave a busy index to the next pass instead of blocking a writer.
		if x.source != sourceOf(transcriptRef(s)) || !x.mu.TryLock() {
			return errStaleHead
		}
		defer x.mu.Unlock()
		t := a.transcripts
		t.mu.Lock()
		current := t.indexes[id] == x
		t.mu.Unlock()
		if !current || !x.isReady() || !bytes.Equal(x.epoch, h.epoch) {
			return errStaleHead
		}
		return write(tx)
	})
}

// scanTurns finds the turns of session id's transcript, which stands at h,
// from where the last pass left off.
func (a *App) scanTurns(ctx context.Context, id string, h transcriptHead, prices priceSnapshot, kept map[string]*scanning) error {
	pricing := prices.sum()
	k := kept[id]
	if k == nil {
		var err error
		if k, err = a.loadScan(ctx, id); err != nil {
			return err
		}
		kept[id] = k
	}
	if !bytes.Equal(k.state.GetEpoch(), h.epoch) {
		// A shrink since heads may not have reached the follower yet.
		if err := a.transcripts.warm(ctx, id); err != nil {
			return err
		}
		if h.prev != nil {
			if err := a.rebaseTurns(ctx, id, h, k); err != nil {
				return err
			}
			k.reprice = nil
		}
	}
	if !bytes.Equal(k.state.GetEpoch(), h.epoch) {
		// Rewritten: what was found no longer locates anything.
		if err := a.dropExternal(ctx, id, h); err != nil {
			return err
		}
		k.state, k.owner, k.reprice = &apppb.TurnScan{Epoch: h.epoch, Pricing: pricing}, nil, nil
		k.calls.reset()
		if err := a.updateScan(ctx, id, h, func(tx state.Tx) error {
			if err := k.calls.save(tx, id); err != nil {
				return err
			}
			return saveScan(tx, id, k.state)
		}); err != nil {
			return err
		}
	}
	if h.items < k.state.GetScanned() {
		// An interrupted replay can leave a prefix under the original
		// epoch. Never stamp a full scan with prices for just that prefix.
		if err := a.transcripts.warm(ctx, id); err != nil {
			return err
		}
		fresh, ok := h.index.scanHead()
		if !ok || !bytes.Equal(fresh.epoch, h.epoch) || fresh.items < k.state.GetScanned() {
			return errStaleHead
		}
		h = fresh
	}
	if k.state.GetScanned() < h.start {
		// Its offsets start further on.
		k.state.Scanned = h.start
	}
	if !bytes.Equal(k.state.GetPricing(), pricing) {
		if err := a.repriceCalls(ctx, id, h, prices, pricing, k); err != nil {
			return err
		}
		if !bytes.Equal(k.state.GetPricing(), pricing) {
			return nil
		}
	}
	if k.state.GetScanned() >= h.items {
		return nil
	}
	if err := a.readNodeTurns(ctx, id, &k.turns); err != nil {
		return err
	}
	nodes := k.turns.under(h.epoch)
	for range scanPages {
		from := k.state.GetScanned()
		if from >= h.items {
			return nil
		}
		page, err := a.transcripts.read(ctx, transcript(id), from, scanPage, 4<<20, true, prices)
		if err != nil || !bytes.Equal(page.Epoch[:], h.epoch) || len(page.Entries) == 0 {
			// Changed meanwhile: the next pass sees how.
			return err
		}
		var save []*apppb.Turn
		for _, b := range page.Entries {
			o := k.state.GetScanned()
			if o >= h.items {
				break
			}
			it := &apppb.Item{}
			if proto.Unmarshal(b, it) == nil {
				if it.GetUsage() != nil {
					k.calls.add(it)
				}
				for _, r := range k.step(o, it, h.epoch, nodes) {
					if !slices.Contains(save, r) {
						save = append(save, r)
					}
				}
			}
			k.state.Scanned++
		}
		err = a.updateScan(ctx, id, h, func(tx state.Tx) error {
			for _, r := range save {
				if err := saveTurn(tx, id, r); err != nil {
					return err
				}
			}
			if err := k.calls.save(tx, id); err != nil {
				return err
			}
			return saveScan(tx, id, k.state)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// repriceCalls rebuilds session id's "model-calls" for the range already
// scanned under pricing, leaving turns and turn ownership untouched.
func (a *App) repriceCalls(ctx context.Context, id string, h transcriptHead, prices priceSnapshot, pricing []byte, k *scanning) error {
	through := k.state.GetScanned()
	if through <= h.start {
		k.reprice = nil
		k.state.Pricing = pricing
		return nil
	}
	if k.calls.sum.GetUsage().GetRequests() == 0 && len(k.calls.keys) == 0 {
		k.reprice = nil
		next := proto.CloneOf(k.state)
		next.Pricing = pricing
		if err := a.updateScan(ctx, id, h, func(tx state.Tx) error {
			return saveScan(tx, id, next)
		}); err != nil {
			return err
		}
		k.state = next
		return nil
	}
	r := k.reprice
	if r == nil || !bytes.Equal(r.epoch, h.epoch) || !bytes.Equal(r.pricing, pricing) || r.through != through || r.from < h.start {
		r = &repricing{
			epoch:   bytes.Clone(h.epoch),
			pricing: bytes.Clone(pricing),
			prices:  prices,
			from:    h.start,
			through: through,
			calls:   newModelCalls(),
		}
		k.reprice = r
	}
	for range scanPages {
		if r.from >= r.through {
			break
		}
		limit := int(min(uint64(scanPage), r.through-r.from))
		page, err := a.transcripts.read(ctx, transcript(id), r.from, limit, 4<<20, true, r.prices)
		if err != nil || !bytes.Equal(page.Epoch[:], h.epoch) {
			k.reprice = nil
			return err
		}
		if r.from < page.Start {
			r.from = min(page.Start, r.through)
			continue
		}
		if len(page.Entries) == 0 {
			k.reprice = nil
			return nil
		}
		for _, b := range page.Entries {
			if r.from >= r.through {
				break
			}
			it := &apppb.Item{}
			if proto.Unmarshal(b, it) == nil && it.GetUsage() != nil {
				r.calls.add(it)
			}
			r.from++
		}
	}
	if r.from < r.through {
		return nil
	}
	stale := r.calls.stale(k.calls)
	r.calls.dirty = true
	if len(stale)+len(r.calls.changed)+2 > scanBatch {
		for batch := range slices.Chunk(stale, scanBatch) {
			if err := a.updateScan(ctx, id, h, func(tx state.Tx) error {
				for _, n := range batch {
					if err := tx.Delete(modelCallsOf(id), turnID(n)); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
	} else {
		for _, n := range stale {
			r.calls.changed[n] = nil
		}
	}
	next := proto.CloneOf(k.state)
	next.Pricing = r.pricing
	if err := a.updateScan(ctx, id, h, func(tx state.Tx) error {
		if err := r.calls.save(tx, id); err != nil {
			return err
		}
		return saveScan(tx, id, next)
	}); err != nil {
		return err
	}
	k.state = next
	k.calls = r.calls
	k.reprice = nil
	return nil
}

// priceAt is how the usage at offset o is priced, as b says: as the turn
// this Node ran that it is of is priced, else as the agent reports.
func (b *priceBook) priceAt(nodes []nodeTurn, o uint64) turnPrice {
	if i := lastStarting(nodes, o); i >= 0 && (nodes[i].end == nil || o < *nodes[i].end) {
		return b.through(nodes[i].provider, nodes[i].recorded)
	}
	return turnPrice{}
}

// step takes the item at offset o into the turn it belongs to and returns
// the records of found turns it changed.
func (k *scanning) step(o uint64, it *apppb.Item, epoch []byte, nodes []nodeTurn) []*apppb.Turn {
	var out []*apppb.Turn
	// A turn this Node ran starts where it says, as one the agent began on
	// its own has no message to start at.
	if i := lastStarting(nodes, o); i >= 0 && int64(nodes[i].start) > k.ownerStart() {
		out = k.close(o, out)
		k.own(nodes[i].id, nil)
		return out
	}
	u := it.GetUser()
	boundary := it.GetCompaction() != nil || u != nil && u.GetAttachedTo() == "" && !u.GetSteer()
	if n, ok := k.turns.node[k.state.GetOwner()]; boundary && ok && k.steers && (n.end != nil && o < *n.end || n.end == nil && n.unfinished) {
		boundary = false
	}
	if boundary || k.state.GetOwner() == "" {
		out = k.close(o, out)
		r := &apppb.Turn{Id: externalID(o), Epoch: epoch, Start: o, External: true, StartedMs: it.GetAtMs(), EndedMs: it.GetAtMs()}
		k.own(r.GetId(), r)
		k.add(it)
		return append(out, r)
	}
	if k.owner == nil {
		return out
	}
	k.add(it)
	return append(out, k.owner)
}

// own makes the turn id, found as r if found, the one items go to.
func (k *scanning) own(id string, r *apppb.Turn) {
	k.state.Owner, k.state.Seen, k.owner = id, nil, r
}

// ownerStart is where the turn items go to started; -1 before the first.
func (k *scanning) ownerStart() int64 {
	if k.owner != nil {
		return int64(k.owner.GetStart())
	}
	if n, ok := k.turns.node[k.state.GetOwner()]; ok {
		return int64(n.start)
	}
	return -1
}

// close ends the found turn items went to, if any, at o.
func (k *scanning) close(o uint64, out []*apppb.Turn) []*apppb.Turn {
	r := k.owner
	if r == nil {
		return out
	}
	r.End = &o
	if r.Outcome == nil {
		r.Outcome = &apppb.TurnOutcome{Status: apppb.TurnStatus_TURN_STATUS_COMPLETED}
	}
	if !slices.Contains(out, r) {
		out = append(out, r)
	}
	return out
}

// add counts it to the found turn items go to.
func (k *scanning) add(it *apppb.Item) {
	r := k.owner
	if at := it.GetAtMs(); at > r.GetEndedMs() {
		r.EndedMs = at
	}
	if r.GetStartedMs() == 0 {
		r.StartedMs = it.GetAtMs()
	}
	if it.GetInterruption() != nil {
		// Stopped by its user: an agent outside the Node is not ended
		// under it.
		r.Outcome = &apppb.TurnOutcome{Status: apppb.TurnStatus_TURN_STATUS_CANCELLED}
	}
	u := it.GetUsage()
	if u == nil || slices.Contains(k.state.GetSeen(), it.GetId()) {
		return
	}
	if len(k.state.Seen) == maxSeenUsage {
		k.state.Seen = slices.Delete(k.state.Seen, 0, 1)
	}
	k.state.Seen = append(k.state.Seen, it.GetId())
	if r.Usage == nil {
		r.Usage = &apppb.TurnUsage{}
	}
	countUsage(r.Usage, u, u.GetPriced())
}

// lastStarting is the index of the last of nodes, sorted by start, that
// starts at or before o; -1 if none does.
func lastStarting(nodes []nodeTurn, o uint64) int {
	i, _ := slices.BinarySearchFunc(nodes, o+1, func(n nodeTurn, at uint64) int {
		if n.start < at {
			return -1
		}
		return 1
	})
	return i - 1
}

// nodeTurns are the turns this Node ran in the transcript under epoch,
// by where they start; a first turn starts before there is an epoch.
func (l *nodeTurnLog) under(epoch []byte) []nodeTurn {
	var out []nodeTurn
	for _, n := range l.node {
		if bytes.Equal(n.epoch, epoch) || n.start == 0 {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(x, y nodeTurn) int {
		if x.start != y.start {
			return int(int64(x.start) - int64(y.start))
		}
		return strings.Compare(x.id, y.id)
	})
	return out
}

// readNodeTurns takes up into l the changes to the turns this Node ran of
// session id since the last read.
func (a *App) readNodeTurns(ctx context.Context, id string, l *nodeTurnLog) error {
	if l.node == nil {
		l.node = map[string]nodeTurn{}
	}
	for {
		page, err := a.srv.Read(ctx, turnsOf(id), l.after, 256, 4<<20)
		if err != nil {
			return err
		}
		for _, e := range page.Rows {
			l.after = e.Version
			if e.Deleted {
				delete(l.node, e.ID)
				continue
			}
			r := &apppb.Turn{}
			if proto.Unmarshal(e.Data, r) != nil || r.GetExternal() {
				continue
			}
			l.node[r.GetId()] = nodeTurn{id: r.GetId(), epoch: r.GetEpoch(), start: r.GetStart(), end: r.End, unfinished: r.GetOutcome() == nil, provider: r.GetProvider(), recorded: priceOf(r)}
		}
		if !page.More {
			return nil
		}
	}
}

// unmarkedSteers are the agents that record a message given to a running
// turn as another user message, with nothing to tell it from a prompt.
var unmarkedSteers = []string{"codex", "pi"}

// loadScan takes up where the scan of session id left off.
func (a *App) loadScan(ctx context.Context, id string) (*scanning, error) {
	calls, err := a.loadModelCalls(ctx, id)
	if err != nil {
		return nil, err
	}
	k := &scanning{state: &apppb.TurnScan{}, turns: nodeTurnLog{node: map[string]nodeTurn{}}, calls: calls}
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		k.steers = slices.Contains(unmarkedSteers, s.GetAgent())
		b, ok, err := tx.Get(turnScans, id)
		if err != nil || !ok {
			return err
		}
		if err := proto.Unmarshal(b, k.state); err != nil {
			k.state = &apppb.TurnScan{}
			return nil
		}
		if strings.HasPrefix(k.state.GetOwner(), "x") {
			r, ok, err := loadTurn(tx, id, k.state.GetOwner())
			if err != nil {
				return err
			}
			if !ok {
				k.state = &apppb.TurnScan{}
			}
			k.owner = r
		}
		return nil
	})
	return k, err
}

func saveScan(tx state.Tx, id string, s *apppb.TurnScan) error {
	b, err := proto.Marshal(s)
	if err != nil {
		return err
	}
	return tx.Put(turnScans, id, b)
}

// dropExternal deletes the turns of session id found in its transcript.
func (a *App) dropExternal(ctx context.Context, id string, h transcriptHead) error {
	var drop []string
	for after := uint64(0); ; {
		page, err := a.srv.Read(ctx, turnsOf(id), after, 256, 4<<20)
		if err != nil {
			return err
		}
		for _, e := range page.Rows {
			after = e.Version
			if !e.Deleted && strings.HasPrefix(e.ID, "x") {
				drop = append(drop, e.ID)
			}
		}
		if !page.More {
			break
		}
	}
	// A few at a time: a transaction writes at most so many rows, and
	// what one leaves the next pass drops.
	for batch := range slices.Chunk(drop, scanBatch) {
		if err := a.updateScan(ctx, id, h, func(tx state.Tx) error {
			for _, d := range batch {
				if err := tx.Delete(turnsOf(id), d); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
