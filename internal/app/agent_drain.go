package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

var (
	errBackground = errors.New("background check failed, retry later, and restart the Node if it keeps failing")
	errUnasked    = fmt.Errorf("%w: the agent did not say what runs in the background", errBackground)
)

func backgroundFailure(err error) error {
	if errors.Is(err, errBackgroundInit) {
		return errBackgroundInit
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: timed out", errBackground)
	}
	return errBackground
}

// A long lease must not stop other sessions from starting turns.
const maxLeaseDrain = 2 * time.Second

// maxUnasked is how long an operation goes on asking an agent that does
// not say what runs in the background, before it fails. A variable for
// tests.
var maxUnasked = time.Minute

type drainStatus struct {
	*slog.Logger
	output        *operationLog
	leases, tasks int
	checked       map[*generation]uint64
	// unasked is since when the agents have not said what runs in the
	// background, asked outside the gates and, as time is short there,
	// within them.
	unasked [2]time.Time
}

// drain waits outside the gates for background work. After yielding a
// drain window, wait for existing leases to end before trying again.
func (m *manager) drain(ctx context.Context, op *apppb.AgentOperation, agents []string, uses func(*generation) bool) ([]*generation, error) {
	log := &drainStatus{Logger: slog.With("operation", op.GetId(), "agent", op.GetAgent())}
	yielded := false
	for ctx.Err() == nil {
		leases, starts := m.a.gens.leaseActivity(uses)
		tasks, known, err := m.taskCount(ctx, agents, log, false)
		if err != nil {
			return nil, err
		}
		if known && leases == 0 && tasks == 0 {
			// A different agent may be slow to report its live sessions.
			// Let that refresh finish outside the drain deadline.
			m.waitingFor(ctx, op, 0, 0, log)
			log.Info("checking background work before agent update")
			if err := m.a.refreshBackground(ctx); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				log.Warn("agent update failed during background refresh")
				return nil, backgroundFailure(err)
			}

			if tasks, known, err = m.taskCount(ctx, agents, log, false); err != nil {
				return nil, err
			}
			if known && tasks == 0 {
				log.checked = starts
			}
		}
		if known && tasks == 0 && (log.checked != nil || leases > 0 && !yielded) {
			curs, ready, err := m.tryDrain(ctx, op, agents, uses, log)
			if err != nil || ready {
				return curs, err
			}
			log.checked = nil
			yielded = true
		} else if leases+tasks > 0 || !known {
			if known {
				// Waiting for work is no time spent unasked within the gates.
				log.unasked[1] = time.Time{}
			}
			m.waitingFor(ctx, op, leases, tasks, log)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(drainEvery):
		}
	}
	return nil, ctx.Err()
}

// taskCount counts the agents' sessions with background tasks running;
// known is false where none is known of but not every agent has said. It
// fails once that has been so for maxUnasked, gated or not.
func (m *manager) taskCount(ctx context.Context, agents []string, log *drainStatus, gated bool) (n int, known bool, err error) {
	since := &log.unasked[0]
	if gated {
		since = &log.unasked[1]
	}
	known = true
	for _, id := range agents {
		tasks, err := m.tasks(ctx, id)
		n, known = n+tasks, known && err == nil
	}
	switch {
	case n > 0 || known:
		*since = time.Time{}
		return n, true, nil
	case since.IsZero():
		*since = time.Now()
		log.Warn("an agent did not say what runs in the background, asking again")
	case time.Since(*since) >= maxUnasked:
		return 0, false, errUnasked
	}
	return 0, false, nil
}

// tryDrain detaches the drained programs before releasing the gates.
// Slow shutdown, planning and installation run with no generation to lease.
func (m *manager) tryDrain(ctx context.Context, op *apppb.AgentOperation, agents []string, uses func(*generation) bool, log *drainStatus) ([]*generation, bool, error) {
	curs, lift, err := m.a.holdAgents(agents)
	if err != nil {
		return nil, false, err
	}
	start := time.Now()
	window, cancel := context.WithTimeout(ctx, maxLeaseDrain)
	defer cancel()
	release := sync.OnceFunc(func() {
		lift()
		log.Info("agent gates released", "agents", agents, "held_ms", time.Since(start).Milliseconds())
	})
	defer release()
	// A slow state read must not extend the lease gate.
	stop := context.AfterFunc(window, release)
	defer stop()
	log.Info("agent gates acquired", "agents", agents)
	for window.Err() == nil {
		leases, now := m.a.gens.leaseActivity(uses)
		if log.checked != nil {
			if !maps.Equal(now, log.checked) {
				release()
				log.Info("turn activity changed during background refresh")
				if log.output == nil {
					log.output = m.logs.open(op.Id, nil)
				}
				_, _ = fmt.Fprintln(log.output, "A turn started during the background check. Checking again.")
				return nil, false, nil
			}
		} else if leases == 0 {
			if err := m.a.refreshBackground(window); err != nil {
				if window.Err() != nil {
					return nil, false, ctx.Err()
				}
				return nil, false, backgroundFailure(err)
			}
		}
		tasks, known, err := m.taskCount(window, agents, log, true)
		if err != nil || !known {
			return nil, false, err
		}
		if tasks > 0 {
			release()
			log.Info("agent update waiting for background work", "sessions", tasks)
			m.waitingFor(ctx, op, leases, tasks, log)
			return nil, false, nil
		}
		if leases == 0 {
			if !stop() || window.Err() != nil {
				break
			}
			for _, cur := range curs {
				if !cur.owned {
					continue
				}
				m.a.mu.Lock()
				m.a.replacing[cur.ID] = true
				m.a.mu.Unlock()
				m.a.gens.retire(cur.ID)
			}
			op.WaitingFor = 0
			return curs, true, nil
		}
		m.waitingFor(window, op, leases, 0, log)
		select {
		case <-window.Done():
		case <-time.After(drainEvery):
		}
	}
	log.Info("yielding agent gates after drain deadline")
	return nil, false, ctx.Err()
}

func (m *manager) waitingFor(ctx context.Context, op *apppb.AgentOperation, leases, tasks int, log *drainStatus) {
	n := uint32(leases + tasks)
	if log.leases != leases || log.tasks != tasks {
		log.leases, log.tasks = leases, tasks
		if log.output == nil {
			log.output = m.logs.open(op.GetId(), nil)
		}
		if n == 0 {
			_, _ = fmt.Fprintln(log.output, "Checking for background work.")
		} else {
			_, _ = fmt.Fprintf(log.output, "Waiting for background work (sessions: %d, active leases: %d).\n", tasks, leases)
		}
		log.Info("agent operation waiting", "waiting_for", n, "leases", leases, "background_sessions", tasks)
	}
	wait := &apppb.AgentWait{Operation: op.Id, Agent: op.Agent, Phase: apppb.AgentPhase_AGENT_PHASE_WAITING, ActiveLeases: uint32(leases), BackgroundSessions: uint32(tasks), Refreshing: n == 0}
	if proto.Equal(op.Wait, wait) {
		return
	}
	if err := m.a.srv.Update(ctx, func(tx state.Tx) error {
		cur, err := loadOperation(tx, op.GetId())
		if err != nil || cur == nil || cur.GetPhase() != apppb.AgentPhase_AGENT_PHASE_WAITING {
			return err
		}
		cur.WaitingFor = n
		cur.Wait = wait
		return saveOperation(tx, cur)
	}); err == nil {
		op.WaitingFor = n
		op.Wait = wait
	}
}
