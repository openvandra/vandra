package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// planReadTimeout bounds one agent's plan read, its program's run included.
	planReadTimeout = 30 * time.Second
	// planLaterMax bounds how long the Node waits, as an agent asks, before
	// asking it for its plan again.
	planLaterMax = time.Hour
	// planFresh is how long a plan read is good for a person asking.
	planFresh = 5 * time.Minute
)

// PlanReader reads the plan of the agent's own sign-in on request, for an
// agent that does not say it with its turns: when asked for, or after a
// turn of that sign-in ended, afterTurn. It decides itself whether a read
// is due and bounds how often it asks the agent, and returns windows only
// when it has read them anew: none when it has not, or when the agent has
// none to say. After a turn, a read due that it may not ask yet it answers
// with a *PlanLater, and the Node asks again then.
type PlanReader interface {
	PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error)
}

// PlanLater says a plan read is due but may not be asked of the agent
// before After has passed.
type PlanLater struct{ After time.Duration }

func (l *PlanLater) Error() string { return "plan read later" }

type planReads struct {
	mu    sync.Mutex
	plans map[string]*planRead
}

type accountPlanJob struct {
	agent    string
	provider string
}

// accountPlanQueue runs local agent account plan reads one at a time so
// refreshing quotas never launches every account's CLI process at once.
type accountPlanQueue struct {
	mu      sync.Mutex
	running bool
	queued  []accountPlanJob
	slot    chan struct{}
}

func (q *accountPlanQueue) acquire(ctx context.Context) (func(), bool) {
	q.mu.Lock()
	if q.slot == nil {
		q.slot = make(chan struct{}, 1)
	}
	slot := q.slot
	q.mu.Unlock()
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, true
	case <-ctx.Done():
		return nil, false
	}
}

func (a *App) enqueueAccountPlanReads(ctx context.Context, jobs ...accountPlanJob) {
	if len(jobs) == 0 {
		return
	}
	a.accountPlans.mu.Lock()
	a.accountPlans.queued = append(a.accountPlans.queued, jobs...)
	start := !a.accountPlans.running
	if start {
		a.accountPlans.running = true
	}
	a.accountPlans.mu.Unlock()
	if start {
		go a.runAccountPlanQueue(ctx)
	}
}

func (a *App) runAccountPlanQueue(ctx context.Context) {
	for {
		a.accountPlans.mu.Lock()
		if len(a.accountPlans.queued) == 0 {
			a.accountPlans.running = false
			a.accountPlans.mu.Unlock()
			return
		}
		job := a.accountPlans.queued[0]
		a.accountPlans.queued[0] = accountPlanJob{}
		a.accountPlans.queued = a.accountPlans.queued[1:]
		if len(a.accountPlans.queued) == 0 {
			a.accountPlans.queued = nil
		}
		a.accountPlans.mu.Unlock()

		for {
			read, version, afterTurn := a.plans.next(ctx, job.provider)
			if read == nil {
				break
			}
			if afterTurn {
				// Hand off after-turn reads so a PlanLater wait does not stall
				// queued manual reads; accountPlans.acquire still serializes
				// the plugin call itself.
				go func(read context.Context, version string, job accountPlanJob) {
					a.readAccountPlan(read, job.agent, job.provider, version, true)
					a.readAccountPlansAsked(ctx, job.agent, job.provider)
				}(read, version, job)
				break
			}
			a.readAccountPlan(read, job.agent, job.provider, version, false)
		}
	}
}

type planRead struct {
	version string
	manual  bool
	current map[string]bool
	pending map[string]bool
	cancel  context.CancelFunc
}

func (p *planReads) start(planID, version, session string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.plans == nil {
		p.plans = map[string]*planRead{}
	}
	read, busy := p.plans[planID]
	if !busy || read.version != version {
		if busy && read.cancel != nil {
			read.cancel()
		}
		read = &planRead{version: version, manual: session == ""}
		p.plans[planID] = read
	}
	if session != "" {
		if read.pending == nil {
			read.pending = map[string]bool{}
		}
		read.pending[session] = true
	}
	return !busy
}

func (p *planReads) cancel(planID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if read := p.plans[planID]; read != nil && read.cancel != nil {
		read.cancel()
	}
}

func (p *planReads) archived(session string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, read := range p.plans {
		delete(read.pending, session)
		delete(read.current, session)
		if read.current != nil && len(read.current) == 0 && len(read.pending) == 0 {
			read.cancel()
		}
	}
}

func (p *planReads) next(ctx context.Context, planID string) (context.Context, string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	read := p.plans[planID]
	if read == nil {
		return nil, "", false
	}
	if read.cancel != nil {
		read.cancel()
	}
	if ctx.Err() != nil || !read.manual && len(read.pending) == 0 {
		delete(p.plans, planID)
		return nil, "", false
	}
	afterTurn := !read.manual
	timeout := planReadTimeout
	if afterTurn {
		read.current, read.pending = read.pending, nil
		timeout += planLaterMax
	}
	read.manual = false
	ctx, read.cancel = context.WithTimeout(ctx, timeout)
	return ctx, read.version, afterTurn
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
	var accountIDs []string
	if err := q.a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && isLocalAgentAccount(p.GetKind()) {
			accountIDs = append(accountIDs, p.GetId())
		}
	}); err != nil {
		return nil, err
	}
	mode := &apppb.Antigravity{}
	var accountPlans []accountPlanJob
	if err := q.a.update(ctx, func(tx state.Tx) error {
		accountPlans = nil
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
		offeredAccounts := map[string]bool{}
		for _, o := range q.a.offeredNow() {
			gen := q.a.gens.currentOf(o.ID)
			if gen == nil || antigravityOff(o.ID, acp) {
				continue
			}
			if aa, ok := as[AgentAccounts](gen.Agent); ok && aa.AgentAccounts() {
				offeredAccounts[o.ID] = true
			}
			if _, ok := as[PlanReader](gen.Agent); !ok {
				continue
			}
			planID := "home:" + o.ID
			if fresh, err := planIsFreshTx(tx, planID, o.ID); err != nil || fresh {
				continue
			}
			version, _, err := tx.Get(sharePrivate, homePlanVersion+o.ID)
			if err != nil {
				return err
			}
			if q.a.plans.start(planID, string(version), "") {
				go q.a.readPlansAsked(run, o.ID)
			}
		}
		for _, pid := range accountIDs {
			p, err := loadProvider(tx, pid)
			if isNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !isLocalAgentAccount(p.GetKind()) || p.GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT || !offeredAccounts[p.GetAgent()] {
				continue
			}
			if fresh, err := planIsFreshTx(tx, pid, p.GetAgent()); err != nil || fresh {
				continue
			}
			if q.a.plans.start(pid, p.GetKeyVersion(), "") {
				accountPlans = append(accountPlans, accountPlanJob{agent: p.GetAgent(), provider: pid})
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	q.a.enqueueAccountPlanReads(run, accountPlans...)
	return nil, nil
}

// planIsFreshTx says whether planID was read lately enough that a person
// asking needs no new read, whatever its plugin remembers.
func planIsFreshTx(tx state.Tx, planID, agent string) (bool, error) {
	b, ok, err := tx.Get(limits, planID)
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

func (a *App) readPlanAfterTurn(ctx context.Context, session, id, version string) {
	if _, ok := as[PlanReader](a.agent(id)); !ok {
		return
	}
	planID := "home:" + id
	var start bool
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err != nil || s.GetUnlisted() {
			return err
		}
		current, err := currentHomePlan(tx, id, version)
		if err == nil && current {
			start = a.plans.start(planID, version, session)
		}
		return err
	})
	if err != nil {
		slog.Warn("plan read registration failed", "agent", id, "reason", limitsFailure(err))
	}
	if start {
		go a.readPlansAsked(ctx, id)
	}
}

func (a *App) readPlansAsked(ctx context.Context, id string) {
	planID := "home:" + id
	for {
		read, version, afterTurn := a.plans.next(ctx, planID)
		if read == nil {
			return
		}
		a.readPlan(read, id, version, afterTurn)
	}
}

func (a *App) readAccountPlanAfterTurn(ctx context.Context, session, agentID string, p *Provider, version string) {
	if p == nil || !isLocalAgentAccount(p.Kind) || !a.supportsAgentAccounts(agentID) {
		return
	}
	var start bool
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err != nil || s.GetUnlisted() {
			return err
		}
		id, _, err := currentPlanID(tx, agentID, p, version)
		if err == nil && id != "" {
			start = a.plans.start(p.ID, version, session)
		}
		return err
	})
	if err != nil {
		slog.Warn("account plan read registration failed", "agent", agentID, "provider", p.ID, "reason", limitsFailure(err))
	}
	if start {
		go a.readAccountPlansAsked(ctx, agentID, p.ID)
	}
}

func (a *App) readAccountPlansAsked(ctx context.Context, agentID, providerID string) {
	for {
		read, version, afterTurn := a.plans.next(ctx, providerID)
		if read == nil {
			return
		}
		a.readAccountPlan(read, agentID, providerID, version, afterTurn)
	}
}

// readAccountPlan reads one local agent account's plan limits and drops the
// result if the account signed out, re-logged in, or was removed meanwhile.
func (a *App) readAccountPlan(ctx context.Context, agentID, providerID, version string, afterTurn bool) {
	ref := &Provider{ID: providerID, Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}
	var err error
	var before map[string]*apppb.LimitWindow
	var windows []*apppb.LimitWindow
	for {
		releaseSlot, ok := a.accountPlans.acquire(ctx)
		if !ok {
			return
		}
		read, cancel := context.WithTimeout(ctx, planReadTimeout)
		held, errAcquire := a.gens.acquire(read, agentID)
		if errAcquire != nil {
			cancel()
			releaseSlot()
			return
		}
		aa, ok := as[AgentAccounts](held.Agent)
		var valid bool
		if ok && aa.AgentAccounts() {
			_ = a.srv.Update(read, func(tx state.Tx) error {
				id, _, err := currentPlanID(tx, agentID, ref, version)
				valid = err == nil && id != ""
				return err
			})
		}
		if !valid {
			held.release()
			cancel()
			releaseSlot()
			return
		}
		before, err = planWindows(read, a.srv, providerID)
		if err != nil {
			held.release()
			cancel()
			releaseSlot()
			return
		}
		windows, err = aa.AccountPlanLimits(read, ref, afterTurn)
		held.release()
		cancel()
		releaseSlot()
		var later *PlanLater
		if !afterTurn || !errors.As(err, &later) {
			break
		}
		wait := time.NewTimer(min(max(later.After, time.Second), planLaterMax))
		select {
		case <-wait.C:
		case <-held.retiring:
			wait.Stop()
		case <-ctx.Done():
			wait.Stop()
			return
		}
	}
	if ctx.Err() != nil || err == nil && len(windows) == 0 {
		return
	}
	failed := err != nil || !validLimits(windows)
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		if !failed {
			room, err := notChangedSince(tx, providerID, windows, before)
			if err != nil || len(room) == 0 {
				return err
			}
			return observeLimits(tx, agentID, ref, version, room)
		}
		if id, _, err := currentPlanID(tx, agentID, ref, version); err != nil || id == "" {
			return err
		}
		data, ok, err := tx.Get(limits, providerID)
		if err != nil || !ok {
			return err
		}
		row := &apppb.ProviderLimits{}
		if err := proto.Unmarshal(data, row); err != nil {
			return err
		}
		row.RefreshFailedAtMs = time.Now().UnixMilli()
		return putMessage(tx, limits, providerID, row)
	}); err != nil {
		slog.Warn("account plan not kept", "agent", agentID, "provider", providerID, "reason", limitsFailure(err))
	}
}

// readPlan keeps what agent says anew of its plan, waiting, after a turn,
// as long as it asks. One agent failing leaves the others, and what was
// kept of it, as they were.
func (a *App) readPlan(ctx context.Context, id, version string, afterTurn bool) {
	var err error
	var before map[string]*apppb.LimitWindow
	var windows []*apppb.LimitWindow
	for {
		read, cancel := context.WithTimeout(ctx, planReadTimeout)
		held, errAcquire := a.gens.acquire(read, id)
		if errAcquire != nil {
			cancel()
			return
		}
		reader, ok := as[PlanReader](held.Agent)
		current, _, errVersion := a.srv.Get(read, sharePrivate, homePlanVersion+id)
		if !ok || errVersion != nil || string(current.Data) != version {
			held.release()
			cancel()
			return
		}
		// What is kept as the read is asked, not before a wait for it.
		before, err = planWindows(read, a.srv, "home:"+id)
		if err != nil {
			held.release()
			cancel()
			return
		}
		windows, err = reader.PlanLimits(read, afterTurn)
		held.release()
		cancel()
		var later *PlanLater
		if !afterTurn || !errors.As(err, &later) {
			break
		}
		wait := time.NewTimer(min(max(later.After, time.Second), planLaterMax))
		select {
		case <-wait.C:
		case <-held.retiring:
			wait.Stop()
		case <-ctx.Done():
			wait.Stop()
			return
		}
	}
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
			return observeLimits(tx, id, nil, version, room)
		}
		if ok, err := currentHomePlan(tx, id, version); err != nil || !ok {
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
