package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Accounted is an agent that can report how its own configuration signs in.
type Accounted interface {
	// Account asks the agent's own interface, without sending a turn, how
	// it signs in and the uses that permits: restrictions nil permits
	// every use. An agent whose restrictions depend on an account it
	// cannot yet tell returns restricted with nothing allowed. It returns
	// ErrSignedOut when that interface says it needs signing in.
	Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error)
}

// Restricting is an Accounted agent whose account may permit only some
// uses: no turn but a person's starts on it until its account has said
// which. Others' accounts permit every use, and are not waited on.
type Restricting interface {
	Accounted
	RestrictsUses()
}

// ErrSignedOut is an agent's own interface saying it is not signed in.
var ErrSignedOut = errors.New("agent not signed in")

// accountsEvery is how often the agents are asked again how they sign in,
// so that signing in or out outside Vandra shows.
const accountsEvery = 5 * time.Minute

// accountsLoop asks the agents how they sign in now and then, and when
// woken, until ctx ends.
func (a *App) accountsLoop(ctx context.Context) {
	t := time.NewTicker(accountsEvery)
	defer t.Stop()
	a.queueAccountProbe("")
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.queueAccountProbe("")
		case <-a.accountsPoke:
			for _, id := range a.takeAccountProbes() {
				if ctx.Err() != nil {
					return
				}
				a.probeAccountsOf(ctx, id)
			}
		}
	}
}

// queueAccountProbe coalesces requests by agent. An empty id requests every
// current agent; the signal never blocks a command or the periodic loop.
func (a *App) queueAccountProbe(id string) {
	ids := []string{id}
	if id == "" {
		ids = nil
		for _, gen := range a.gens.all() {
			ids = append(ids, gen.ID)
		}
	}
	a.accountsMu.Lock()
	for _, id := range ids {
		if id != "" {
			a.accountProbesPending[id] = struct{}{}
		}
	}
	a.accountsMu.Unlock()
	select {
	case a.accountsPoke <- struct{}{}:
	default:
	}
}

// probeAccounts preserves the synchronous test and in-process helper contract;
// the live Node uses queueAccountProbe and the serialized loop above.
func (a *App) probeAccounts(ctx context.Context) {
	a.turns.Go(func() { a.probeAccountsOf(ctx, "") })
}

func (a *App) takeAccountProbes() []string {
	a.accountsMu.Lock()
	defer a.accountsMu.Unlock()
	ids := make([]string, 0, len(a.accountProbesPending))
	for id := range a.accountProbesPending {
		ids = append(ids, id)
		delete(a.accountProbesPending, id)
	}
	slices.Sort(ids)
	return ids
}

// probeAccountsOf asks how the agents sign in: every one, or agent id's
// alone.
func (a *App) probeAccountsOf(ctx context.Context, id string) {
	for _, gen := range a.gens.all() {
		if id != "" && gen.ID != id {
			continue
		}
		a.probeAccount(ctx, gen)
	}
}

// probeAccount asks gen's agent how it signs in and saves the answer,
// unless gen was replaced or retired meanwhile.
func (a *App) probeAccount(ctx context.Context, gen *generation) {
	o := gen.Offered
	agent, ok := as[Accounted](o.Agent)
	if !ok {
		return
	}
	probe, cancel := context.WithTimeout(ctx, offerTimeout)
	defer cancel()
	account, restrictions, err := agent.Account(probe)
	if err != nil && !errors.Is(err, ErrSignedOut) {
		slog.Warn("agent account probe failed", "agent", o.ID, "error", err)
	}
	if ctx.Err() != nil {
		return
	}
	saved := false
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		if a.gens.currentOf(o.ID) != gen {
			return nil
		}
		if err != nil {
			state := apppb.AgentState_AGENT_STATE_FAILED
			if errors.Is(err, ErrSignedOut) {
				state = apppb.AgentState_AGENT_STATE_SIGNED_OUT
			}
			return saveState(tx, o.ID, state, err.Error())
		}
		saved = true
		if a.sessionAccounts[o.ID] {
			// Its turns say which account to show; what its account
			// permits is always the probe's to say, as it may have
			// changed since.
			if err := saveRestrictions(tx, o.ID, restrictions); err != nil {
				return err
			}
			return readyAgain(tx, o.ID)
		}
		return saveAccount(tx, o.ID, account, restrictions)
	})
	if err != nil && ctx.Err() == nil {
		slog.Warn("agent state not saved", "agent", o.ID, "error", err)
	}
	if err == nil && saved && a.gens.report(gen) {
		// The turns that waited for it may start now, if it allows them.
		a.lifted(o.ID)
	}
}

func (o *output) Account(account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions) error {
	// Through a provider it is the provider's account, not how the agent
	// signs in of itself.
	if o.t.ref.Provider != nil {
		return nil
	}
	var agent string
	err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		agent = s.GetAgent()
		if err := saveAccount(tx, agent, account, restrictions); err != nil {
			return err
		}
		o.a.sessionAccounts[agent] = true
		return nil
	})
	if err != nil || o.t.use == apppb.AgentUse_AGENT_USE_UNSPECIFIED {
		return err
	}
	// Allowed when it started, the turn may not be on the account it
	// reports now: refused, it goes no further.
	return o.a.srv.Update(o.t.ctx, func(tx state.Tx) error { return mayUse(tx, agent, o.t.use) })
}

func saveAccount(tx state.Tx, id string, account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions) error {
	b, _, err := tx.Get(agents, id)
	if err != nil {
		return err
	}
	agent := &apppb.Agent{}
	if err := proto.Unmarshal(b, agent); err != nil {
		return err
	}
	if account != nil {
		account = &apppb.AgentAccount{Label: truncate(account.GetLabel(), maxModelText), Email: truncate(account.GetEmail(), maxModelText)}
	}
	restrictions = boundRestrictions(restrictions)
	// An account reported through its own interface means it runs.
	state, problem := agent.GetState(), agent.GetProblem()
	if account != nil {
		state, problem = apppb.AgentState_AGENT_STATE_READY, ""
	}
	if proto.Equal(agent.GetAccount(), account) && proto.Equal(agent.GetRestrictions(), restrictions) && agent.GetState() == state {
		return nil
	}
	agent.Account, agent.Restrictions, agent.State, agent.Problem = account, restrictions, state, problem
	return putAgent(tx, id, agent)
}

// saveRestrictions sets the uses agent id's account permits.
func saveRestrictions(tx state.Tx, id string, restrictions *apppb.AgentRestrictions) error {
	agent, err := loadAgent(tx, id)
	if err != nil {
		return err
	}
	restrictions = boundRestrictions(restrictions)
	if proto.Equal(agent.GetRestrictions(), restrictions) {
		return nil
	}
	agent.Restrictions = restrictions
	return putAgent(tx, id, agent)
}

// boundRestrictions keeps an agent's restrictions to the uses there are,
// each once, and a reason of bounded length; nil permits every use.
func boundRestrictions(r *apppb.AgentRestrictions) *apppb.AgentRestrictions {
	if r == nil {
		return nil
	}
	out := &apppb.AgentRestrictions{Restricted: r.GetRestricted(), Reason: truncate(r.GetReason(), maxModelText)}
	for _, u := range r.GetAllowed() {
		if _, known := apppb.AgentUse_name[int32(u)]; known && u != apppb.AgentUse_AGENT_USE_UNSPECIFIED && !slices.Contains(out.Allowed, u) {
			out.Allowed = append(out.Allowed, u)
		}
	}
	return out
}

// readyAgain makes agent id ready if it was signed out.
func readyAgain(tx state.Tx, id string) error {
	b, _, err := tx.Get(agents, id)
	if err != nil {
		return err
	}
	agent := &apppb.Agent{}
	if err := proto.Unmarshal(b, agent); err != nil || agent.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT {
		return err
	}
	agent.State = apppb.AgentState_AGENT_STATE_READY
	return putAgent(tx, id, agent)
}

func saveState(tx state.Tx, id string, state apppb.AgentState, problem string) error {
	b, _, err := tx.Get(agents, id)
	if err != nil {
		return err
	}
	agent := &apppb.Agent{}
	if err := proto.Unmarshal(b, agent); err != nil {
		return err
	}
	if state != apppb.AgentState_AGENT_STATE_FAILED {
		problem = ""
	}
	agent.State, agent.Problem = state, truncate(problem, maxModelText)
	return putAgent(tx, id, agent)
}

func putAgent(tx state.Tx, id string, agent *apppb.Agent) error {
	b, err := proto.Marshal(agent)
	if err != nil {
		return err
	}
	return tx.Put(agents, id, b)
}
