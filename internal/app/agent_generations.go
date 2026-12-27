package app

import (
	"context"
	"sync"

	"github.com/openvandra/keywire/go/state"
)

// generations holds, by agent id, the generation of each agent's plugin
// that new work runs on, while the Node runs: agents are registered,
// replaced and retired live, and each generation stays up until the work
// that leased it ends.
//
// Work leases the current generation as it starts (a turn, a background
// task, a history read) and releases it as it ends. Registering an agent
// anew makes a new generation current; the old one is drained: its done
// closes once its last lease is released, and its owner then closes its
// process. A gate holds new leases back, so that an update can wait for
// the leases taken to be released and replace the program with nothing
// running from it.
type generations struct {
	mu      sync.Mutex
	current map[string]*generation
	// The manager serializes launches, including live replacements.
	launching string
	// gates are the agents gated, each with a channel that closes when
	// the gate is lifted.
	gates map[string]chan struct{}
	// draining are the generations retired and still leased.
	draining map[*generation]struct{}
	// A retired Waker can still wake after its last lease, until Close returns.
	closingWakers map[*generation]struct{}
}

// generation is one start of an agent's plugin.
type generation struct {
	Offered
	// N counts the agent's generations, from 1, across the Node's run.
	N uint64
	// Installation is the id of the AgentInstallation it runs.
	Installation string
	// owned says the App closes Agent once the generation is done, set
	// as it is registered; stop ends its loops, under mu.
	owned   bool
	canWake bool
	stop    func()
	// A model picker can request models without starting the agent's commands again.
	modelPoke, commandPoke *waker
	// Capture capabilities before registration. A plugin restarting under its
	// startup lock must not block a refresh command's state transaction.
	sessionModels SessionModelSource
	// Under App.mu, an accountReads entry means a read is running.
	// Its value says whether another read was requested meanwhile.
	accountReads     map[accountProbeKey]bool
	accountProbes    map[accountProbeKey]accountProbe
	accountProbeSlot chan struct{}
	// reported says its account has said, once, the uses it permits.
	reported bool

	leases     int
	turnStarts uint64
	// retired is set once another generation replaced it or the agent was
	// retired; done closes when it is retired and leased by nothing.
	retired  bool
	retiring chan struct{}
	done     chan struct{}
}

// lease is a hold on a generation, released once.
type lease struct {
	*generation
	g    *generations
	once sync.Once
}

func newGenerations() *generations {
	return &generations{
		current:       map[string]*generation{},
		gates:         map[string]chan struct{}{},
		draining:      map[*generation]struct{}{},
		closingWakers: map[*generation]struct{}{},
	}
}

// register makes o, running installation, its agent's current generation,
// and retires the one it replaces, returned to be closed once drained.
func (g *generations) register(o Offered, installation string) (now, replaced *generation) {
	return g.registerLive(o, installation, false)
}

func (g *generations) registerLive(o Offered, installation string, owned bool) (now, replaced *generation) {
	// Query plugin capabilities outside the registry lock.
	_, canWake := as[Waker](o.Agent)
	source, _ := as[SessionModelSource](o.Agent)
	now = &generation{
		Offered: o, Installation: installation, N: 1, owned: owned, canWake: canWake, sessionModels: source,
		retiring: make(chan struct{}), done: make(chan struct{}),
		modelPoke: newWaker(), commandPoke: newWaker(),
		accountReads: make(map[accountProbeKey]bool), accountProbes: make(map[accountProbeKey]accountProbe),
		accountProbeSlot: make(chan struct{}, 1),
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	old := g.current[o.ID]
	if old != nil {
		now.N = old.N + 1
		g.retireLocked(old)
	}
	g.current[o.ID] = now
	return now, old
}

// retire takes agent id's generation out of use, returned to be closed
// once drained; nil if there is none.
func (g *generations) retire(id string) *generation {
	g.mu.Lock()
	defer g.mu.Unlock()
	old := g.current[id]
	if old != nil {
		delete(g.current, id)
		g.retireLocked(old)
	}
	return old
}

func (g *generations) retireLocked(old *generation) {
	if old.canWake {
		g.closingWakers[old] = struct{}{}
	}
	old.retired = true
	close(old.retiring)
	if old.leases == 0 {
		close(old.done)
	} else {
		g.draining[old] = struct{}{}
	}
}

// Never wait for discovery inside a write transaction. Reconcile owns the
// only write to found and holds reconciling until launches have settled.
func (a *App) archiveAgent(id string) (*generation, string) {
	g := a.gens
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gates[id] != nil || g.launching == id {
		return nil, archiveLoading
	}
	for old := range g.closingWakers {
		if old.ID == id {
			return nil, archiveChanging
		}
	}
	gen := g.current[id]
	if gen == nil && a.mgr != nil && !a.mgr.archiveReady() {
		return nil, archiveLoading
	}
	return gen, ""
}

func (g *generations) closeRetired(gen *generation) {
	if c, ok := gen.Agent.(interface{ Close() }); ok && gen.owned {
		c.Close()
	}
	g.mu.Lock()
	delete(g.closingWakers, gen)
	g.mu.Unlock()
}

// acquire leases agent id's current generation, waiting while the agent is
// gated, until ctx ends.
func (g *generations) acquire(ctx context.Context, id string) (*lease, error) {
	for {
		l, gated := g.tryAcquire(id)
		if l != nil {
			return l, nil
		}
		if !gated {
			return nil, &state.Rejection{Code: "unavailable", Message: "no agent " + id + " on this Node"}
		}
		gate := g.gateOf(id)
		if gate == nil {
			continue
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
}

func (g *generations) gateOf(id string) <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gates[id]
}

// tryAcquire leases agent id's current generation without waiting: nil if
// there is none, gated if one is held at a gate.
func (g *generations) tryAcquire(id string) (l *lease, gated bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gates[id] != nil {
		return nil, true
	}
	cur := g.current[id]
	if cur == nil {
		return nil, false
	}
	cur.leases++
	return &lease{generation: cur, g: g}, false
}

// currentOf is agent id's current generation, nil if none.
func (g *generations) currentOf(id string) *generation {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.current[id]
}

// started sets gen's stop, unless its loops started already or it was
// retired; it says whether they are to start now.
func (g *generations) started(gen *generation, stop func()) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if gen.stop != nil || gen.retired {
		return false
	}
	gen.stop = stop
	return true
}

// stopped ends gen's loops, if they started.
func (g *generations) stopped(gen *generation) {
	g.mu.Lock()
	stop := gen.stop
	g.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// refresh has agent id's loops ask it again now, or every agent's when id
// is empty: what an agent offers can change without its program changing.
func (g *generations) refresh(id string) {
	g.mu.Lock()
	var current []*generation
	if id == "" {
		for _, cur := range g.current {
			current = append(current, cur)
		}
	} else if cur := g.current[id]; cur != nil {
		current = append(current, cur)
	}
	g.mu.Unlock()
	for _, gen := range current {
		gen.refresh()
	}
}

func (gen *generation) refresh() {
	gen.modelPoke.wake()
	gen.commandPoke.wake()
}

// leasedWhere counts the leases held of the generations, current or
// retired, that match says are wanted.
func (g *generations) leasedWhere(match func(*generation) bool) int {
	n, _ := g.leaseActivity(match)
	return n
}

// leaseActivity also remembers turns that start and end during an
// ungated background refresh, even when both samples see zero leases.
func (g *generations) leaseActivity(match func(*generation) bool) (int, map[*generation]uint64) {
	starts := make(map[*generation]uint64)
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, cur := range g.current {
		if match(cur) {
			n += cur.leases
			starts[cur] = cur.turnStarts
		}
	}
	for old := range g.draining {
		if match(old) {
			n += old.leases
			starts[old] = old.turnStarts
		}
	}
	return n, starts
}

// report notes that gen's account said the uses it permits; it says
// whether that is the first time.
func (g *generations) report(gen *generation) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	first := !gen.reported
	gen.reported = true
	return first
}

// unreported says gen is of an agent whose account may restrict its uses
// and has not yet said how: what it permits is not known.
func (g *generations) unreported(gen *generation) bool {
	if _, ok := as[Restricting](gen.Agent); !ok {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return !gen.reported
}

// rename names agent id's current generation name.
func (g *generations) rename(id, name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if cur := g.current[id]; cur != nil {
		cur.Name = name
	}
}

// all are the current generations, in no order.
func (g *generations) all() []*generation {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]*generation, 0, len(g.current))
	for _, cur := range g.current {
		out = append(out, cur)
	}
	return out
}

// running lists current generations and retired ones with leases.
func (g *generations) running() []*generation {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]*generation, 0, len(g.current)+len(g.draining))
	for _, cur := range g.current {
		out = append(out, cur)
	}
	for old := range g.draining {
		out = append(out, old)
	}
	return out
}

// release ends the lease; later calls do nothing.
// Only dispatched turns can leave new background work. A title poll
// still holds a lease but does not invalidate a refresh once it finishes.
func (l *lease) startTurn() {
	l.g.mu.Lock()
	l.turnStarts++
	l.g.mu.Unlock()
}

func (l *lease) release() {
	l.once.Do(func() {
		l.g.mu.Lock()
		defer l.g.mu.Unlock()
		l.leases--
		if l.leases > 0 {
			return
		}
		if l.retired {
			delete(l.g.draining, l.generation)
			close(l.done)
		}
	})
}

// gate holds back new leases of agent id until lift is called, and
// returns its current generation, nil if none. One gate at a time: a
// second fails as "busy".
func (g *generations) gate(id string) (cur *generation, lift func(), err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.gates[id] != nil {
		return nil, nil, &state.Rejection{Code: "busy", Message: "agent " + id + " is already held"}
	}
	ch := make(chan struct{})
	g.gates[id] = ch
	var once sync.Once
	return g.current[id], func() {
		once.Do(func() {
			g.mu.Lock()
			delete(g.gates, id)
			g.mu.Unlock()
			close(ch)
		})
	}, nil
}
