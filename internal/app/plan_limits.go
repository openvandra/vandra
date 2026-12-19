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
	// planAfterTurnTimeout bounds a read after a turn, which an agent may
	// begin only once its own pacing allows: an hour later at most.
	planAfterTurnTimeout = time.Hour + planReadTimeout
	// planFresh is how long a plan read is good for a person asking.
	planFresh = 5 * time.Minute
)

// PlanReader reads the plan of the agent's own sign-in on request, for an
// agent that does not say it with its turns: when asked for, or after a
// turn of that sign-in ended, afterTurn. It decides itself whether a read
// is due and bounds how often it asks the agent, after a turn waiting if
// need be until it may ask again, and returns windows only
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
	// after holds the reads after a turn, by the session of the turn,
	// which archiving that session ends.
	after map[*context.CancelFunc]string
}

func (p *planReads) afterTurn(session string, cancel *context.CancelFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.after == nil {
		p.after = map[*context.CancelFunc]string{}
	}
	p.after[cancel] = session
}

func (p *planReads) afterTurnDone(cancel *context.CancelFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.after, cancel)
}

// archived ends the reads after the turns of session.
func (p *planReads) archived(session string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for cancel, of := range p.after {
		if of == session {
			(*cancel)()
			delete(p.after, cancel)
		}
	}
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
// after a turn of its own sign-in in session ended: never holding up or
// failing it, nor the session's next. Archiving the session ends it.
func (a *App) readPlanAfterTurn(ctx context.Context, session, id string, agent Agent) {
	if _, ok := as[PlanReader](agent); !ok {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	a.plans.afterTurn(session, &cancel)
	go func() {
		defer a.plans.afterTurnDone(&cancel)
		defer cancel()
		a.readPlan(ctx, id, agent, true)
	}()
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
	before, err := planWindows(ctx, a.srv, "home:"+id)
	if err != nil {
		return
	}
	limit := planReadTimeout
	if afterTurn {
		limit = planAfterTurnTimeout
	}
	read, cancel := context.WithTimeout(ctx, limit)
	windows, err := reader.PlanLimits(read, afterTurn)
	cancel()
	if ctx.Err() != nil || err == nil && len(windows) == 0 {
		return
	}
	failed := err != nil || !validLimits(windows)
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		if !failed {
			room, err := notChangedSince(tx, "home:"+id, windows, before)
			if err != nil || len(room) == 0 {
				return err
			}
			return observeLimits(tx, id, nil, string(version.Data), room)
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

// planWindows are the windows kept of plan, by id.
func planWindows(ctx context.Context, srv *state.State, plan string) (map[string]*apppb.LimitWindow, error) {
	b, ok, err := srv.Get(ctx, limits, plan)
	if err != nil || !ok {
		return nil, err
	}
	row := &apppb.ProviderLimits{}
	if err := proto.Unmarshal(b.Data, row); err != nil {
		return nil, err
	}
	kept := map[string]*apppb.LimitWindow{}
	for _, w := range row.GetWindows() {
		kept[w.GetId()] = w
	}
	return kept, nil
}

// notChangedSince is what of a read's windows the plan has room for: the
// windows kept since the read began, as they were not before, came later
// than what it read, and stay; of its own windows, those not among them,
// in its order, fill what room is left. Windows are compared whole, their
// observation time with them, so no clock orders them; both are in the
// store, and a read does not outlive the Node that began it.
func notChangedSince(tx state.Tx, plan string, windows []*apppb.LimitWindow, before map[string]*apppb.LimitWindow) ([]*apppb.LimitWindow, error) {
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
		if !proto.Equal(w, before[w.GetId()]) {
			later[w.GetId()] = true
		}
	}
	room := slices.DeleteFunc(slices.Clone(windows), func(w *apppb.LimitWindow) bool {
		return later[w.GetId()]
	})
	return room[:min(len(room), MaxLimitWindows-len(later))], nil
}
