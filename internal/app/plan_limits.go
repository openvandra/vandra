package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Bowl42/keywire/go"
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

// limitsReader answers "limits.read".
type limitsReader struct{ a *App }

func (q limitsReader) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's devices read limits"}
	}
	if proto.Unmarshal(args, &apppb.ReadLimits{}) != nil {
		return nil, invalid("malformed limits read")
	}
	var acp bool
	fresh := map[string]bool{}
	offered := q.a.offeredNow()
	if err := q.a.srv.Update(ctx, func(tx state.Tx) error {
		mode, err := loadAntigravity(tx)
		if err != nil {
			return err
		}
		acp = usesACP(mode)
		for _, o := range offered {
			if fresh[o.ID], err = planIsFresh(tx, o.ID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	for _, o := range offered {
		gen := q.a.gens.currentOf(o.ID)
		if gen == nil || antigravityOff(o.ID, acp) || fresh[o.ID] {
			continue
		}
		q.a.readPlan(ctx, o.ID, gen.Agent, false)
	}
	return nil, nil
}

// planIsFresh says whether agent's own plan was read lately enough that
// a person asking needs no new read, whatever its plugin remembers.
func planIsFresh(tx state.Tx, agent string) (bool, error) {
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
	read, cancel := context.WithTimeout(ctx, planReadTimeout)
	windows, err := reader.PlanLimits(read, afterTurn)
	cancel()
	if err != nil {
		slog.Debug("plan not read", "agent", id, "err", err)
		return
	}
	if !validLimits(windows) {
		return
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error { return observeLimits(tx, id, nil, windows) }); err != nil {
		slog.Warn("plan not kept", "agent", id, "err", err)
	}
}
