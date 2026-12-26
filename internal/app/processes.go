package app

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const processesName = "processes"

const (
	// processesEvery is how often the agents' processes are measured.
	processesEvery = 10 * time.Second
	// processesAsk bounds asking an agent for its processes, and measuring
	// them.
	processesAsk = 5 * time.Second
	// maxProcessRows bounds the rows of "processes".
	maxProcessRows = 256
	// rssStep is how far a row's memory moves before it is written again,
	// unless a twentieth of it is more.
	rssStep = 4 << 20
)

// Running is an Agent that runs processes of its own for some of its
// sessions, which may stay between turns.
type Running interface {
	// Processes gives each process it runs now, by session id.
	Processes(ctx context.Context) (map[string]Process, error)
}

// Process is a process an agent runs for a session: Pid is the root of its
// tree; Provider, where ProviderKnown, the provider's id it runs with, as
// it was started, empty for the agent's own configuration; Carries says
// an earlier Node left it with work that may still be going on; Tasks says
// the process itself lists background tasks at work, false where it does
// not say; Wakes says when the process is to wake its session, as it
// scheduled, empty where it has nothing scheduled or does not say. Wakeups
// are the first due of what Wakes tells of, and MoreWakeups counts the
// others; none where the agent only says Wakes. WakeupsStale says they may
// have changed since the agent listed them. Idle says it is known to have
// no work of its own and nothing scheduled, false where that is not known.
type Process struct {
	Pid           int
	Provider      string
	ProviderKnown bool
	Carries       bool
	Tasks         bool
	Wakes         string
	Wakeups       []*apppb.ScheduledWakeup
	MoreWakeups   int
	WakeupsStale  bool
	Idle          bool
}

// processesSoon is r's processes, asked for no longer than processesAsk.
func processesSoon(ctx context.Context, r Running) (map[string]Process, error) {
	ctx, cancel := context.WithTimeout(ctx, processesAsk)
	defer cancel()
	return r.Processes(ctx)
}

// processesNow is each agent process running now, by session id, measured.
func (a *App) processesNow(ctx context.Context) (map[string]*apppb.AgentProcess, error) {
	ctx, cancel := context.WithTimeout(ctx, processesAsk)
	defer cancel()
	roots := map[string]Process{}
	agents := map[string]Agent{}
	gens := a.gens.running()
	// Older generations first, so that a session's row is its newest.
	slices.SortFunc(gens, func(x, y *generation) int { return cmp.Compare(x.N, y.N) })
	for _, gen := range gens {
		r, ok := as[Running](gen.Agent)
		if !ok {
			continue
		}
		got, err := r.Processes(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range slices.Sorted(maps.Keys(got)) {
			if _, exists := roots[s]; exists || len(roots) < maxProcessRows {
				agents[s] = gen.Agent
				roots[s] = got[s]
			}
		}
	}
	var pids []int
	for _, p := range roots {
		pids = append(pids, p.Pid)
	}
	usage, err := agentprocess.Measure(ctx, pids)
	if err != nil {
		return nil, err
	}
	out := map[string]*apppb.AgentProcess{}
	for s, p := range roots {
		if u, ok := usage[p.Pid]; ok {
			row := &apppb.AgentProcess{RssBytes: u.RSS, FootprintBytes: u.Footprint, StartedMs: u.Started.UnixMilli(), Processes: uint32(u.Processes),
				Carries: p.Carries}
			if p.ProviderKnown {
				row.Provider = proto.String(p.Provider)
			}

			a.runningOn(s, row)
			out[s] = row
		}
	}
	if err := a.commandPorts(ctx, out, agents); err != nil {
		return nil, err
	}
	return out, nil
}

// runningOn completes row, session id's process, with what the Node knows
// of it: a turn running on a process that carries no earlier work runs
// with the provider the turn was given, whether or not the agent says it.
func (a *App) runningOn(id string, row *apppb.AgentProcess) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.active[id]
	if t == nil {
		return
	}
	if !row.GetCarries() {
		row.Provider = proto.String("")
		if t.ref.Provider != nil {
			row.Provider = proto.String(t.ref.Provider.ID)
		}
	}
}

// processFeed keeps a collection of agent processes as source measures
// them every every, writing only rows that changed by more than a little.
type processFeed struct {
	every time.Duration
	// poke has it measure again at once.
	poke   <-chan struct{}
	source func(ctx context.Context) (map[string]*apppb.AgentProcess, error)
	// write puts the rows of set and deletes those of gone.
	write func(ctx context.Context, set map[string]*apppb.AgentProcess, gone []string) error
}

func (f processFeed) run(ctx context.Context) {
	shown := map[string]*apppb.AgentProcess{}
	t := time.NewTicker(f.every)
	defer t.Stop()
	for {
		now, err := f.source(ctx)
		if err == nil {
			set, gone := processChanges(shown, now)
			if len(set) > 0 || len(gone) > 0 {
				err = f.write(ctx, set, gone)
			}
			if err == nil {
				maps.Copy(shown, set)
				for _, s := range gone {
					delete(shown, s)
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("agent processes not shown", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-f.poke:
		}
	}
}

// pokeProcesses has the processes loop measure them again now.
func (a *App) pokeProcesses() {
	select {
	case a.processesPoke <- struct{}{}:
	default:
	}
}

// processChanges is what to write for now of what shows shown: the rows
// new or changed by more than a little, and those gone.
func processChanges(shown, now map[string]*apppb.AgentProcess) (map[string]*apppb.AgentProcess, []string) {
	set := map[string]*apppb.AgentProcess{}
	for s, p := range now {
		if old := shown[s]; old == nil || old.GetStartedMs() != p.GetStartedMs() || old.GetProcesses() != p.GetProcesses() ||
			(old.Provider == nil) != (p.Provider == nil) || old.GetProvider() != p.GetProvider() || old.GetCarries() != p.GetCarries() ||
			!slices.EqualFunc(old.GetCommandPorts(), p.GetCommandPorts(), sameCommandPort) ||
			moved(old.GetRssBytes(), p.GetRssBytes()) || (old.FootprintBytes == nil) != (p.FootprintBytes == nil) ||
			moved(old.GetFootprintBytes(), p.GetFootprintBytes()) {
			set[s] = p
		}
	}
	var gone []string
	for s := range shown {
		if _, ok := now[s]; !ok {
			gone = append(gone, s)
		}
	}
	return set, gone
}

// moved says whether memory went from was to is by more than a little.
func moved(was, is uint64) bool {
	d := max(was, is) - min(was, is)
	return d > max(rssStep, was/20)
}

// processesLoop keeps the "processes" collection as the agents' processes
// run, until ctx ends.
func (a *App) processesLoop(ctx context.Context) {
	processFeed{
		every:  processesEvery,
		poke:   a.processesPoke,
		source: a.processesNow,
		write: func(ctx context.Context, set map[string]*apppb.AgentProcess, gone []string) error {
			return a.srv.Update(ctx, func(tx state.Tx) error {
				for s, p := range set {
					b, err := proto.Marshal(p)
					if err != nil {
						return err
					}
					if err := tx.Put(processesName, s, b); err != nil {
						return err
					}
				}
				for _, s := range gone {
					if err := tx.Delete(processesName, s); err != nil {
						return err
					}
				}
				return nil
			})
		},
	}.run(ctx)
}
