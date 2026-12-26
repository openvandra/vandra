package app

import (
	"context"
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	modelCallsPrefix = "model-calls/"
	modelCallsSum    = "sum"
	// maxModelCalls bounds the requests of a session kept one by one;
	// the sum counts them all.
	maxModelCalls = 512
)

func modelCallsOf(session string) string { return modelCallsPrefix + session }

// countUsage adds request u to sum, its cost only if priced.
func countUsage(sum *apppb.TurnUsage, u *apppb.Usage, priced bool) {
	sum.Requests++
	sum.Input += u.GetInput()
	sum.CacheRead += u.GetCacheRead()
	sum.CacheWrite += u.GetCacheWrite()
	sum.Output += u.GetOutput()
	if m := u.GetModel(); m != "" && !slices.Contains(sum.Models, m) && len(sum.Models) < maxModels {
		sum.Models = append(sum.Models, m)
	}
	if priced {
		sum.Cost += u.GetCost()
		if u.GetEstimated() {
			sum.Estimated += u.GetCost()
		}
		return
	}
	sum.Unpriced++
	if sum.Why == nil {
		sum.Why = &apppb.UnpricedCounts{}
	}
	countWhy(sum.Why, u.GetUnpriced())
}

// modelCalls is what the scan keeps of a session's "model-calls" between
// passes, and the rows it changed since they were last saved.
type modelCalls struct {
	sum *apppb.ModelCalls
	// keys are those of the requests kept as rows, oldest first: the
	// last is request sum.usage.requests's.
	keys []uint64
	// changed are the rows to write, by n; nil deletes one.
	changed map[int64]*apppb.ModelCall
	dirty   bool
}

func newModelCalls() *modelCalls {
	return &modelCalls{sum: &apppb.ModelCalls{Usage: &apppb.TurnUsage{}}, changed: map[int64]*apppb.ModelCall{}}
}

// add counts the request of usage item it, priced as its turn says, once
// by its id among those kept.
func (c *modelCalls) add(it *apppb.Item) {
	key := seenKey("", it.GetId())
	if slices.Contains(c.keys, key) {
		return
	}
	u := proto.CloneOf(it.GetUsage())
	countUsage(c.sum.Usage, u, u.GetPriced())
	if u.GetPriced() {
		c.sum.Saved += u.GetSaved()
	}
	n := c.sum.Usage.Requests
	if len(c.keys) == maxModelCalls {
		c.drop(n - maxModelCalls)
		c.keys = slices.Delete(c.keys, 0, 1)
	}
	c.keys = append(c.keys, key)
	c.changed[n] = &apppb.ModelCall{N: n, AtMs: it.GetAtMs(), Usage: u, Key: key}
	c.dirty = true
}

// drop deletes request n's row, or forgets it if not yet written.
func (c *modelCalls) drop(n int64) {
	if c.changed[n] != nil {
		delete(c.changed, n)
		return
	}
	c.changed[n] = nil
}

// stale returns the row numbers old kept that c does not overwrite.
func (c *modelCalls) stale(old *modelCalls) []int64 {
	if old == nil || len(old.keys) == 0 {
		return nil
	}
	last := old.sum.GetUsage().GetRequests()
	first := last - int64(len(old.keys)) + 1
	var drop []int64
	for n := first; n <= last; n++ {
		if c.changed[n] == nil {
			drop = append(drop, n)
		}
	}
	return drop
}

// reset forgets every request, as when the transcript was rewritten.
func (c *modelCalls) reset() {
	last := c.sum.GetUsage().GetRequests()
	for i := range c.keys {
		c.drop(last - int64(len(c.keys)) + 1 + int64(i))
	}
	c.keys = nil
	c.sum = &apppb.ModelCalls{Usage: &apppb.TurnUsage{}}
	c.dirty = true
}

// save writes the rows changed since the last save.
func (c *modelCalls) save(tx state.Tx, session string) error {
	if !c.dirty {
		return nil
	}
	name := modelCallsOf(session)
	for n, call := range c.changed {
		var err error
		if call == nil {
			err = tx.Delete(name, turnID(n))
		} else {
			err = putProto(tx, name, turnID(n), call)
		}
		if err != nil {
			return err
		}
	}
	if err := putProto(tx, name, modelCallsSum, c.sum); err != nil {
		return err
	}
	clear(c.changed)
	c.dirty = false
	return nil
}

func putProto(tx state.Tx, collection, id string, m proto.Message) error {
	b, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	return tx.Put(collection, id, b)
}

// loadModelCalls takes up session's "model-calls" as last saved.
func (a *App) loadModelCalls(ctx context.Context, session string) (*modelCalls, error) {
	c := newModelCalls()
	var kept []*apppb.ModelCall
	for after := uint64(0); ; {
		page, err := a.srv.Read(ctx, modelCallsOf(session), after, 256, 4<<20)
		if err != nil {
			return nil, err
		}
		for _, e := range page.Rows {
			after = e.Version
			if e.Deleted {
				continue
			}
			if e.ID == modelCallsSum {
				if proto.Unmarshal(e.Data, c.sum) != nil || c.sum.Usage == nil {
					c.sum = &apppb.ModelCalls{Usage: &apppb.TurnUsage{}}
				}
				continue
			}
			call := &apppb.ModelCall{}
			if proto.Unmarshal(e.Data, call) == nil {
				kept = append(kept, call)
			}
		}
		if !page.More {
			break
		}
	}
	slices.SortFunc(kept, func(x, y *apppb.ModelCall) int { return int(x.GetN() - y.GetN()) })
	for _, call := range kept {
		c.keys = append(c.keys, call.GetKey())
	}
	return c, nil
}
