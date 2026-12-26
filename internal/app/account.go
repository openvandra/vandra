package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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
			if ctx.Err() != nil {
				return
			}
			id, done := a.takeAccountProbe()
			if id != "" {
				if gen := a.gens.currentOf(id); gen != nil {
					a.probeAccount(ctx, gen)
				}
				close(done)
			}
		}
	}
}

// queueAccountProbe coalesces requests by agent. An empty id requests every
// current agent. For a single agent the returned channel closes after
// its queued probe finishes.
func (a *App) queueAccountProbe(id string) <-chan struct{} {
	ids := []string{id}
	if id == "" {
		ids = nil
		for _, gen := range a.gens.all() {
			ids = append(ids, gen.ID)
		}
	}
	a.accountsMu.Lock()
	for _, id := range ids {
		if id != "" && a.accountProbesPending[id] == nil {
			a.accountProbesPending[id] = make(chan struct{})
		}
	}
	done := a.accountProbesPending[id]
	a.accountsMu.Unlock()
	a.pokeAccounts()
	return done
}

// queueAccountProbeAhead queues agent id's probe ahead of the others, so
// that a sign-in's own account is asked next rather than last. It returns
// the channel that closes when that probe finishes.
func (a *App) queueAccountProbeAhead(id string) <-chan struct{} {
	a.accountsMu.Lock()
	if a.accountProbesPending[id] == nil {
		a.accountProbesPending[id] = make(chan struct{})
	}
	if !slices.Contains(a.accountProbesAhead, id) {
		a.accountProbesAhead = append(a.accountProbesAhead, id)
	}
	done := a.accountProbesPending[id]
	a.accountsMu.Unlock()
	a.pokeAccounts()
	return done
}

func (a *App) pokeAccounts() {
	select {
	case a.accountsPoke <- struct{}{}:
	default:
	}
}

func (a *App) takeAccountProbe() (string, chan struct{}) {
	a.accountsMu.Lock()
	defer a.accountsMu.Unlock()
	for len(a.accountProbesAhead) > 0 {
		id := a.accountProbesAhead[0]
		a.accountProbesAhead = a.accountProbesAhead[1:]
		if done := a.accountProbesPending[id]; done != nil {
			delete(a.accountProbesPending, id)
			if len(a.accountProbesPending) > 0 {
				a.pokeAccounts()
			}
			return id, done
		}
	}
	for id, done := range a.accountProbesPending {
		delete(a.accountProbesPending, id)
		if len(a.accountProbesPending) > 0 {
			a.pokeAccounts()
		}
		return id, done
	}
	return "", nil
}

// probeAccount asks gen's agent how it signs in and saves the answer,
// unless gen was replaced or retired meanwhile.
func (a *App) probeAccount(ctx context.Context, gen *generation) {
	o := gen.Offered
	agent, ok := as[Accounted](o.Agent)
	if !ok {
		return
	}
	var reports uint64
	if err := a.srv.Update(ctx, func(state.Tx) error {
		reports = a.sessionAccounts[o.ID]
		return nil
	}); err != nil {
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
	saved, changed := false, false
	saveErr := a.srv.Update(ctx, func(tx state.Tx) error {
		if a.gens.currentOf(o.ID) != gen {
			return nil
		}
		// Only a turn reported while this probe ran supersedes it.
		if a.sessionAccounts[o.ID] != reports {
			saved = true
			return nil
		}
		row, readErr := loadAgent(tx, o.ID)
		if readErr != nil {
			return readErr
		}
		previousState, previousAccount := row.GetState(), row.GetAccount()
		previousRestrictions, previousProblem := row.GetRestrictions(), row.GetProblem()
		if err != nil {
			next := apppb.AgentState_AGENT_STATE_FAILED
			if errors.Is(err, ErrSignedOut) {
				next = apppb.AgentState_AGENT_STATE_SIGNED_OUT
				if err := clearHomePlan(tx, o.ID); err != nil {
					return err
				}
			}
			setAgentState(row, next, err.Error())
		} else {
			saved = true
			row.Restrictions = boundRestrictions(restrictions)
			if err := setAccount(tx, o.ID, row, account); err != nil {
				return err
			}
		}
		changed = row.GetState() != previousState || !proto.Equal(row.GetAccount(), previousAccount)
		if !changed && proto.Equal(row.GetRestrictions(), previousRestrictions) && row.GetProblem() == previousProblem {
			return nil
		}
		if err := putAgent(tx, o.ID, row); err != nil {
			return err
		}
		if changed {
			return a.agentSignInChanged(tx, o.ID, row.GetState())
		}
		return nil
	})
	if saveErr != nil {
		if ctx.Err() == nil {
			slog.Warn("agent state not saved", "agent", o.ID, "error", saveErr)
		}
		return
	}
	if changed {
		gen.refresh()
	}
	if saved && a.gens.report(gen) {
		// The turns that waited for it may start now, if it allows them.
		a.lifted(o.ID)
	}
}

func (o *output) Account(account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions) error {
	if o.t.planless {
		return nil
	}
	if o.t.ref.Provider != nil {
		if !isLocalAgentAccount(o.t.ref.Provider.Kind) {
			return nil
		}
		var p *apppb.Provider
		err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, o.id)
			if err != nil {
				return err
			}
			p, err = o.a.updateLocalAccountFromTurn(tx, s.GetAgent(), o.t.ref.Provider.ID, o.t.homeVersion, account, restrictions)
			return err
		})
		if err != nil || p == nil || o.t.use == apppb.AgentUse_AGENT_USE_UNSPECIFIED {
			return err
		}
		return checkRestrictions("account "+p.GetName(), p.GetRestrictions(), o.t.use)
	}
	var agent string
	err := o.a.srv.Update(o.t.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, o.id)
		if err != nil {
			return err
		}
		agent = s.GetAgent()
		// A delayed report must not switch the account back after a probe
		// or another turn replaced the sign-in.
		before, _, err := tx.Get(sharePrivate, homePlanVersion+agent)
		if err != nil || string(before) != o.t.homeVersion {
			return err
		}
		changed, st, err := saveAccountChanged(tx, agent, account, restrictions)
		if err != nil {
			return err
		}
		o.a.sessionAccounts[agent]++
		if changed {
			if err := o.a.agentSignInChanged(tx, agent, st); err != nil {
				return err
			}
			// Only this turn may follow a version change it just caused.
			after, _, err := tx.Get(sharePrivate, homePlanVersion+agent)
			if err != nil {
				return err
			}
			o.t.homeVersion = string(after)
		}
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
	_, _, err := saveAccountChanged(tx, id, account, restrictions)
	return err
}

func saveAccountChanged(tx state.Tx, id string, account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions) (bool, apppb.AgentState, error) {
	agent, err := loadAgent(tx, id)
	if err != nil {
		return false, 0, err
	}
	previousAccount, previousState := agent.GetAccount(), agent.GetState()
	if err := setAccount(tx, id, agent, account); err != nil {
		return false, 0, err
	}
	restrictions = boundRestrictions(restrictions)
	signInChanged := agent.GetState() != previousState || !proto.Equal(agent.GetAccount(), previousAccount)
	if !signInChanged && proto.Equal(agent.GetRestrictions(), restrictions) {
		return false, agent.GetState(), nil
	}
	agent.Restrictions = restrictions
	return signInChanged, agent.GetState(), putAgent(tx, id, agent)
}

func setAccount(tx state.Tx, id string, agent *apppb.Agent, account *apppb.AgentAccount) error {
	previous := agent.Account
	agent.Account = nil
	if account != nil {
		agent.Account = &apppb.AgentAccount{Label: truncate(account.GetLabel(), maxModelText), Email: truncate(account.GetEmail(), maxModelText)}
		setAgentState(agent, apppb.AgentState_AGENT_STATE_READY, "")
	}
	// The next sign-in must not lend the previous sign-in's observations.
	if previous != nil && !proto.Equal(previous, agent.Account) {
		return clearHomePlan(tx, id)
	}
	return nil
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

func saveState(tx state.Tx, id string, state apppb.AgentState, problem string) error {
	agent, err := loadAgent(tx, id)
	if err != nil {
		return err
	}
	setAgentState(agent, state, problem)
	return putAgent(tx, id, agent)
}

func (a *App) markAgentState(tx state.Tx, id string, st apppb.AgentState, problem string) error {
	agent, err := loadAgent(tx, id)
	if err != nil {
		return err
	}
	prev := agent.GetState()
	setAgentState(agent, st, problem)
	if err := putAgent(tx, id, agent); err != nil {
		return err
	}
	if prev != agent.GetState() {
		if st == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
			if err := clearHomePlan(tx, id); err != nil {
				return err
			}
		}
		return a.agentSignInChanged(tx, id, agent.GetState())
	}
	return nil
}

func setAgentState(agent *apppb.Agent, state apppb.AgentState, problem string) {
	if state != apppb.AgentState_AGENT_STATE_FAILED {
		problem = ""
	}
	agent.State, agent.Problem = state, truncate(problem, maxModelText)
}

func putAgent(tx state.Tx, id string, agent *apppb.Agent) error {
	b, err := proto.Marshal(agent)
	if err != nil {
		return err
	}
	return tx.Put(agents, id, b)
}
