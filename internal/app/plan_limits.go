package app

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// planReadTimeout bounds one agent's plan read, its program's run included.
	planReadTimeout = 30 * time.Second
	// planFresh is how long a plan read is good for a person asking.
	planFresh = 5 * time.Minute
)

// PlanReader reads the plan of the agent's own sign-in on request, for an
// agent that does not say it with its turns: when asked for, or after a
// turn of that sign-in ended, afterTurn. It decides itself whether a read
// is due and bounds how often it asks the agent, and returns windows only
// when it has read them anew: none when it has not, or when the agent has
// none to say.
type PlanReader interface {
	PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error)
}

// planReads are the agents whose plan is being read: one read of each at
// a time, an ask while one runs already answered by it.
type planReads struct {
	mu   sync.Mutex
	busy map[string]bool
}

func (p *planReads) start(agent string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy[agent] {
		return false
	}
	if p.busy == nil {
		p.busy = map[string]bool{}
	}
	p.busy[agent] = true
	return true
}

func (p *planReads) done(agent string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.busy, agent)
}

// limitsReader answers "limits.read" at once, with what is kept: the
// reads it asks for run in the background, on the Node's own context, so
// neither the query's deadline nor its caller leaving cuts one short.
type limitsReader struct{ a *App }

func (q limitsReader) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ReadLimits{}) != nil {
		return nil, invalid("malformed limits read")
	}
	q.a.mu.Lock()
	run := q.a.runCtx
	q.a.mu.Unlock()
	if run == nil {
		return nil, nil
	}
	mode := &apppb.Antigravity{}
	var toRead []struct {
		id    string
		agent Agent
	}
	if err := q.a.update(ctx, func(tx state.Tx) error {
		b, ok, err := tx.Get(antigravity, antigravityID)
		if err != nil {
			return err
		}
		if ok {
			if err := proto.Unmarshal(b, mode); err != nil {
				return err
			}
		}
		acp := usesACP(mode)
		for _, o := range q.a.offeredNow() {
			gen := q.a.gens.currentOf(o.ID)
			if gen == nil || antigravityOff(o.ID, acp) {
				continue
			}
			if _, ok := as[PlanReader](gen.Agent); !ok {
				continue
			}
			if fresh, err := planIsFreshTx(tx, o.ID); err != nil || fresh {
				continue
			}
			toRead = append(toRead, struct {
				id    string
				agent Agent
			}{o.ID, gen.Agent})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	for _, r := range toRead {
		go q.a.readPlan(run, r.id, r.agent, false)
	}
	return nil, nil
}

// planIsFreshTx says whether agent's own plan was read lately enough that
// a person asking needs no new read, whatever its plugin remembers.
func planIsFreshTx(tx state.Tx, agent string) (bool, error) {
	b, ok, err := tx.Get(limits, "home:"+agent)
	if err != nil || !ok {
		return false, err
	}
	row := &apppb.ProviderLimits{}
	if err := proto.Unmarshal(b, row); err != nil {
		return false, err
	}
	since := time.Now().Add(-planFresh).UnixMilli()
	for _, w := range row.GetWindows() {
		if w.GetAgent() == agent && w.GetObservedAtMs() > since {
			return true, nil
		}
	}
	return false, nil
}

// readPlanAfterTurn lets agent's plugin read its plan, in the background,
// after a turn of its own sign-in ended: never holding up or failing it.
func (a *App) readPlanAfterTurn(ctx context.Context, id string, agent Agent) {
	if _, ok := as[PlanReader](agent); !ok {
		return
	}
	go a.readPlan(ctx, id, agent, true)
}

// readPlan keeps what agent says anew of its plan. One agent failing
// leaves the others, and what was kept of it, as they were.
func (a *App) readPlan(ctx context.Context, id string, agent Agent, afterTurn bool) {
	reader, ok := as[PlanReader](agent)
	if !ok || !a.plans.start(id) {
		return
	}
	defer a.plans.done(id)
	version, _, err := a.srv.Get(ctx, sharePrivate, homePlanVersion+id)
	if err != nil {
		return
	}
	since := time.Now().UnixMilli()
	read, cancel := context.WithTimeout(ctx, planReadTimeout)
	windows, err := reader.PlanLimits(read, afterTurn)
	cancel()
	if ctx.Err() != nil || err == nil && len(windows) == 0 {
		return
	}
	failed := err != nil || !validLimits(windows)
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		if !failed {
			newer, err := notSeenSince(tx, "home:"+id, windows, since)
			if err != nil || len(newer) == 0 {
				return err
			}
			return observeLimits(tx, id, nil, string(version.Data), newer)
		}
		if ok, err := currentHomePlan(tx, id, string(version.Data)); err != nil || !ok {
			return err
		}
		key := "home:" + id
		data, ok, err := tx.Get(limits, key)
		if err != nil || !ok {
			return err
		}
		row := &apppb.ProviderLimits{}
		if err := proto.Unmarshal(data, row); err != nil {
			return err
		}
		row.RefreshFailedAtMs = time.Now().UnixMilli()
		return putMessage(tx, limits, key, row)
	}); err != nil {
		slog.Warn("plan not kept", "agent", id, "reason", limitsFailure(err))
	}
}

// notSeenSince leaves out of a read's windows those the plan has kept an
// observation of since the read began: an event that came while it ran
// says more lately what the read would say.
func notSeenSince(tx state.Tx, plan string, windows []*apppb.LimitWindow, since int64) ([]*apppb.LimitWindow, error) {
	data, ok, err := tx.Get(limits, plan)
	if err != nil || !ok {
		return windows, err
	}
	row := &apppb.ProviderLimits{}
	if err := proto.Unmarshal(data, row); err != nil {
		return nil, err
	}
	later := map[string]bool{}
	for _, w := range row.GetWindows() {
		if w.GetObservedAtMs() >= since {
			later[w.GetId()] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(windows), func(w *apppb.LimitWindow) bool {
		return later[w.GetId()]
	}), nil
}
