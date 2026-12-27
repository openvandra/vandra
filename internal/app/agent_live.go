package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// agent is the Agent of agent id's current generation; nil if there is
// none.
func (a *App) agent(id string) Agent {
	if g := a.gens.currentOf(id); g != nil {
		return g.Agent
	}
	return nil
}

// offeredNow are the agents registered now, by id.
func (a *App) offeredNow() []Offered {
	var list []Offered
	for _, gen := range a.gens.all() {
		list = append(list, gen.Offered)
	}
	slices.SortFunc(list, func(x, y Offered) int { return strings.Compare(x.ID, y.ID) })
	return list
}

// offerAgent makes o its agent's current generation, running installation,
// while the Node runs. The generation it replaces takes no new work and
// is closed, if owned, once the work that leased it ends. owned says the
// App closes o's Agent when it is done with it.
func (a *App) offerAgent(ctx context.Context, o Offered, installation string, owned bool) *generation {
	now, old := a.gens.registerLive(o, installation, owned)
	a.startedLive(now)
	if old != nil {
		a.drain(old)
	}
	_ = a.publishAgents(ctx)
	return now
}

// withdrawAgent takes agent id out of use: its row goes, and its generation is
// closed, if owned, once the work that leased it ends.
func (a *App) withdrawAgent(ctx context.Context, id string) {
	old := a.gens.retire(id)
	if old == nil {
		return
	}
	a.drain(old)
	a.removeGeneration(ctx, old)
}

func (a *App) removeGeneration(ctx context.Context, old *generation) {
	id := old.ID
	a.mu.Lock()
	delete(a.models, id)
	delete(a.ownProviders, id)
	delete(a.agentCommands, id)
	a.mu.Unlock()
	_ = a.srv.Update(ctx, func(tx state.Tx) error { return tx.Delete(agents, id) })
}

// drain stops gen's loops at once and closes its Agent, if owned, once
// its last lease is released.
func (a *App) drain(gen *generation) {
	a.gens.stopped(gen)
	a.transcripts.forgetAgent(gen.Agent)
	go func() {
		<-gen.done
		a.gens.closeRetired(gen)
	}()
}

// startedLive starts the loops of a generation registered while Run runs;
// Run starts those registered before it.
func (a *App) startedLive(gen *generation) {
	a.mu.Lock()
	run := a.runCtx
	a.mu.Unlock()
	if run == nil {
		return
	}
	a.startGeneration(run, gen)
}

// startGeneration runs gen's loops until it is replaced or retired, or ctx
// ends, and asks after it at once.
func (a *App) startGeneration(ctx context.Context, gen *generation) {
	ctx, stop := context.WithCancel(ctx)
	if !a.gens.started(gen, stop) {
		stop()
		return
	}
	o := gen.Offered
	if m, ok := as[ModelCataloger](o.Agent); ok {
		a.turns.Go(func() {
			catalogs := map[string][]*apppb.PluginModels{}
			fetch := func(ctx context.Context) ([]*apppb.PluginModels, error) {
				catalog, err := m.ModelCatalog(ctx)
				if err != nil {
					return nil, err
				}
				if catalog == nil {
					catalog = &apppb.PluginModels{}
				}
				catalog.Models = a.withFamilies(bounded(catalog.GetModels()))
				catalog.OwnProviders = boundedOwnProviders(catalog.GetOwnProviders(), catalog.GetModels())
				return []*apppb.PluginModels{catalog}, nil
			}
			offerLoop(ctx, a, gen, gen.modelPoke, fetch, func(list []*apppb.PluginModels) []*apppb.PluginModels {
				return list[:min(len(list), 1)]
			}, func(list []*apppb.PluginModels) bool {
				catalog := list[0]
				a.models[o.ID] = catalog.GetModels()
				a.ownProviders[o.ID] = catalog.GetOwnProviders()
				return keepOffers(catalogs, o.ID, list)
			})
		})
	} else if m, ok := as[Modeled](o.Agent); ok {
		a.turns.Go(func() {
			offerLoop(ctx, a, gen, gen.modelPoke, m.Models, func(list []*apppb.Model) []*apppb.Model {
				return a.withFamilies(bounded(list))
			}, func(list []*apppb.Model) bool { return keepOffers(a.models, o.ID, list) })
		})
	}
	if c, ok := as[Commanded](o.Agent); ok {
		a.turns.Go(func() {
			offerLoop(ctx, a, gen, gen.commandPoke, c.Commands, boundedCommands, func(list []*apppb.Command) bool { return keepOffers(a.agentCommands, o.ID, list) })
		})
	}
	a.listenWoken(o.Agent)
	a.queueAccountProbe(gen.ID)
	a.pokeHistory()
	a.pokeLedger()
}

// Opening a session can fill an empty catalog or disprove a cached choice.
func (a *App) refreshSessionCatalog(t *turn, result error) {
	if t.lease == nil || t.pool != nil || t.lease.sessionModels == nil {
		return
	}
	cold := t.coldModels && (result == nil || errors.Is(result, context.Canceled))
	if !cold && !errors.Is(result, ErrModelUnavailable) {
		return
	}
	if p := t.ref.Provider; p == nil {
		t.lease.modelPoke.wake()
	} else if isLocalAgentAccount(p.Kind) {
		a.refreshAccountCatalog(t.lease.generation, accountProbeKey{p.ID, t.homeVersion})
	}
}

// agentIDs are the ids of the agents registered now, sorted.
func (a *App) agentIDs() []string {
	var ids []string
	for _, o := range a.offeredNow() {
		ids = append(ids, o.ID)
	}
	return ids
}

// waitGate has session looked at again once agent's gate is lifted.
func (a *App) waitGate(agent, session string) {
	a.waitForAgent(agent, session)
	// The gate may have lifted between tryAcquire and registration.
	if a.gens.gateOf(agent) == nil {
		a.lifted(agent)
	}
}

// waitAccount has session looked at again once gen's account says what
// it permits, or gen is no longer its agent's current generation.
func (a *App) waitAccount(gen *generation, session string) {
	a.waitForAgent(gen.ID, session)
	// The account may have said so between the check and registration.
	if a.gens.currentOf(gen.ID) != gen || !a.gens.unreported(gen) {
		a.lifted(gen.ID)
	}
}

func (a *App) waitForAgent(agent, session string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.waitForAgentLocked(agent, session)
}

func (a *App) waitForAgentLocked(agent, session string) {
	if a.gated[agent] == nil {
		a.gated[agent] = map[string]struct{}{}
	}
	a.gated[agent][session] = struct{}{}
}

// A message accepted before withdrawal still belongs to the session.
// Wait for reconciliation if the agent is temporarily absent.
func (a *App) waitReplacement(agent, session string) bool {
	a.mu.Lock()
	if a.replacing[agent] {
		a.waitForAgentLocked(agent, session)
		a.mu.Unlock()
		return true
	}
	a.mu.Unlock()
	// Reconciliation may have completed since tryAcquire found no agent.
	if a.gens.currentOf(agent) != nil {
		a.touch(session)
		return true
	}
	return false
}

// holdAgent gates agent id, as for an update: no turn starts on it until
// release, which looks again at the sessions that waited meanwhile. It
// returns the generation current now, nil if none.
func (a *App) holdAgent(id string) (cur *generation, release func(), err error) {
	cur, lift, err := a.gens.gate(id)
	if err != nil {
		return nil, nil, err
	}
	return cur, func() {
		lift()
		a.lifted(id)
	}, nil
}

// holdAgents holds each of ids as holdAgent does, all or none, and
// returns the generations current now.
func (a *App) holdAgents(ids []string) (curs []*generation, release func(), err error) {
	var lifts []func()
	release = func() {
		for _, lift := range lifts {
			lift()
		}
	}
	for _, id := range ids {
		cur, lift, err := a.holdAgent(id)
		if err != nil {
			release()
			return nil, nil, err
		}
		lifts = append(lifts, lift)
		if cur != nil {
			curs = append(curs, cur)
		}
	}
	return curs, release, nil
}

// lifted looks again at the sessions that waited on agent's gate.
func (a *App) lifted(agent string) {
	a.mu.Lock()
	waiting := a.gated[agent]
	delete(a.gated, agent)
	a.mu.Unlock()
	for id := range waiting {
		a.touch(id)
	}
}

// closeOwned ends the generations the App started, as the Node stops: a
// Node stopping for a while leaves an agent that can between turns to
// the next, with what it has at work in the background.
func (a *App) closeOwned(cause error) {
	if !errors.Is(cause, ErrDetached) {
		a.stopTerminals()
	}
	for _, gen := range a.gens.all() {
		if !gen.owned {
			continue
		}
		if d, ok := gen.Agent.(interface{ Detach() }); ok && errors.Is(cause, ErrDetached) {
			d.Detach()
		} else if c, ok := gen.Agent.(interface{ Close() }); ok {
			c.Close()
		}
	}
}

// logChanged tells the readers of log it has more, once the App serves.
func (a *App) logChanged(log string) {
	if a.srv != nil {
		a.srv.LogChanged(log)
	}
}
