package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/agentcatalog"
	"github.com/Bowl42/vandra/internal/app/internal/agentfind"
	"github.com/Bowl42/vandra/internal/app/internal/agentops"
	"github.com/Bowl42/vandra/internal/app/internal/netroute"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	agentOperations = "agent-operations"
	// drainEvery is how often an operation waiting on an agent's turns
	// looks whether they ended; restTimeout bounds ending the processes
	// it keeps between turns.
	drainEvery  = time.Second
	restTimeout = time.Minute
)

// plannedOperation is an operation's installer, as planned when it
// starts.
type plannedOperation struct {
	Spec agentops.Spec
	// Version is the release it installs.
	Version string
	// Cleanup, if set, removes what planning left, once it has run.
	Cleanup func()
	// Notes say what planning chose and why, for the operation's log.
	Notes []string
}

// planner plans op's installer for recipe's method, run in dir: for an
// update, of installation; for an install with a Prefix, under it.
type planner func(ctx context.Context, op *apppb.AgentOperation, recipe agentcatalog.Recipe, method agentcatalog.Method, installation *apppb.AgentInstallation, dir string) (plannedOperation, error)

func (m *manager) Install(tx state.Tx, by Origin, in *apppb.InstallAgent) error {
	c, err := changeable(tx, in.GetAgent(), in.GetExpectedRevision())
	if err != nil {
		return err
	}
	r, ok := m.recipe(c.GetRecipe())
	if !ok {
		return unsupported("agent " + c.GetId() + " has no installer")
	}
	method, ok := methodFor(r, in.GetMethod())
	if !ok {
		return unsupported("agent " + c.GetId() + " cannot be installed that way here")
	}
	op := &apppb.AgentOperation{Id: in.GetOperationId(), Agent: c.GetId(), Action: apppb.AgentAction_AGENT_ACTION_INSTALL, Method: in.GetMethod(), Requester: by.Device[:], Revision: c.GetRevision()}
	if in.GetUserPrefix() {
		if op.Prefix = userPrefix(method.UserPrefix); op.Prefix == "" {
			return unsupported("that way installs under no prefix of the user's")
		}
	}
	return m.queue(tx, op)
}

func (m *manager) Update(tx state.Tx, by Origin, up *apppb.UpdateAgent) error {
	c, err := changeable(tx, up.GetAgent(), up.GetExpectedRevision())
	if err != nil {
		return err
	}
	inst := m.installation(c.GetId(), up.GetInstallation())
	if inst == nil {
		return &state.Rejection{Code: "not_found", Message: "no installation " + up.GetInstallation() + " of agent " + c.GetId()}
	}
	if err := m.updatable(c.GetRecipe(), inst); err != nil {
		return err
	}
	return m.queue(tx, &apppb.AgentOperation{Id: up.GetOperationId(), Agent: c.GetId(), Action: apppb.AgentAction_AGENT_ACTION_UPDATE, Method: inst.GetMethod(), Installation: inst.GetId(), Requester: by.Device[:], Revision: c.GetRevision()})
}

// updatable says why "agent.update" cannot update inst of an agent from
// recipe, nil if it can.
func (m *manager) updatable(recipe string, inst *apppb.AgentInstallation) error {
	r, ok := m.recipe(recipe)
	if !ok || inst.GetMethod() == apppb.InstallMethod_INSTALL_METHOD_UNSPECIFIED {
		return unsupported("how it was installed is not known, so it cannot be updated from here")
	}
	if !inst.GetWritable() {
		return unsupported("it is installed where this Node's user cannot write")
	}
	method, ok := methodFor(r, inst.GetMethod())
	if !ok || len(method.Update) == 0 {
		return unsupported("it updates itself")
	}
	if err := method.Updatable(inst.GetTarget()); err != nil {
		return unsupported(err.Error())
	}
	return nil
}

// methodFor is r's method on this platform that installs as method.
func methodFor(r agentcatalog.Recipe, method apppb.InstallMethod) (agentcatalog.Method, bool) {
	for _, m := range r.Methods {
		if m.Method == method && (len(m.Platforms) == 0 || slices.Contains(m.Platforms, runtime.GOOS)) {
			return m, true
		}
	}
	return agentcatalog.Method{}, false
}

// userPrefix is a recipe's user prefix, "~" the home directory, which
// must be under it; empty if there is none.
func userPrefix(prefix string) string {
	home, err := os.UserHomeDir()
	rest, ok := strings.CutPrefix(prefix, "~/")
	if err != nil || !ok || rest == "" || strings.Contains(rest, "..") {
		return ""
	}
	return filepath.Join(home, filepath.FromSlash(rest))
}

func unsupported(msg string) error { return &state.Rejection{Code: "unsupported", Message: msg} }

// installation is agent's installation id as last found; nil if none.
func (m *manager) installation(agent, id string) *apppb.AgentInstallation {
	if o := m.observation(agent, id); o != nil {
		return o.Installation
	}
	return nil
}

// observation is agent's program of installation id as last found; nil
// if none.
func (m *manager) observation(agent, id string) *agentfind.Observation {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, o := range m.found[agent] {
		if o.Installation.GetId() == id {
			return &m.found[agent][i]
		}
	}
	return nil
}

// queue adds op, waiting, unless there are agentops.MaxPending not ended.
func (m *manager) queue(tx state.Tx, op *apppb.AgentOperation) error {
	if cur, err := loadOperation(tx, op.GetId()); err != nil || cur != nil {
		if err != nil {
			return err
		}
		return &state.Rejection{Code: "exists", Message: "operation " + op.GetId() + " exists"}
	}
	ops, err := loadOperations(tx)
	if err != nil {
		return err
	}
	pending := 0
	for _, o := range ops {
		if !agentops.Final(o.GetPhase()) {
			pending++
		}
	}
	if m.a.updateReservedNow() {
		return &state.Rejection{Code: "updating", Message: "this Node is updating itself and restarts soon"}
	}
	if pending >= agentops.MaxPending {
		return &state.Rejection{Code: "busy", Message: "this Node has 8 installs and updates under way: wait for one to end"}
	}
	op.Phase = apppb.AgentPhase_AGENT_PHASE_WAITING
	op.CreatedMs = time.Now().UnixMilli()
	if err := saveOperation(tx, op); err != nil {
		return err
	}
	m.wakeRunner()
	return nil
}

func (m *manager) Cancel(tx state.Tx, _ Origin, cancel *apppb.CancelAgentOperation) error {
	op, err := loadOperation(tx, cancel.GetId())
	if err != nil {
		return err
	}
	if op == nil {
		return &state.Rejection{Code: "not_found", Message: "no operation " + cancel.GetId()}
	}
	switch op.GetPhase() {
	case apppb.AgentPhase_AGENT_PHASE_WAITING:
		m.mu.Lock()
		stop := m.stops[op.GetId()]
		m.mu.Unlock()
		if stop != nil {
			// The runner holds it, waiting on the agent's turns.
			stop()
			return nil
		}
		endOperation(op, apppb.AgentPhase_AGENT_PHASE_CANCELED, "canceled", "canceled before it started")
		if err := saveOperation(tx, op); err != nil {
			return err
		}
		return m.a.agentOperationFinished(tx, op)
	case apppb.AgentPhase_AGENT_PHASE_RUNNING:
		m.mu.Lock()
		stop := m.stops[op.GetId()]
		m.mu.Unlock()
		if stop != nil {
			stop()
		}
		return nil
	case apppb.AgentPhase_AGENT_PHASE_VERIFYING:
		return &state.Rejection{Code: "invalid", Message: "it has installed; it can no longer be canceled"}
	}
	return nil
}

// endOperation moves op to final phase p, failing as code if p is not success.
func endOperation(op *apppb.AgentOperation, p apppb.AgentPhase, code, msg string) {
	op.Phase = p
	op.Wait, op.WaitingFor = nil, 0
	op.EndedMs = time.Now().UnixMilli()
	if code != "" {
		op.Error = &apppb.AgentOperationError{Code: code, Message: truncate(msg, maxModelText)}
	}
}

func (m *manager) wakeRunner() {
	select {
	case m.runPoke <- struct{}{}:
	default:
	}
}

// recoverOperations ends as interrupted the operations the last Node was
// running: an installer cut off is never run again by itself.
func (m *manager) recoverOperations(ctx context.Context) error {
	return m.a.srv.Update(ctx, func(tx state.Tx) error {
		ops, err := loadOperations(tx)
		if err != nil {
			return err
		}
		for _, op := range ops {
			if p := agentops.Recovered(op.GetPhase()); p != op.GetPhase() {
				endOperation(op, p, "interrupted", "the Node stopped while it ran")
				if err := saveOperation(tx, op); err != nil {
					return err
				}
				if err := m.a.agentOperationFinished(tx, op); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// runOperations runs the operations waiting, oldest first, one at a time,
// until ctx ends.
func (m *manager) runOperations(ctx context.Context) {
	for {
		op, err := m.nextOperation(ctx)
		if err != nil {
			return
		}
		if op == nil {
			select {
			case <-ctx.Done():
				return
			case <-m.runPoke:
			}
			continue
		}
		m.operate(ctx, op)
		m.keepLogs(ctx)
	}
}

// keepLogs drops the output of operations no longer kept.
func (m *manager) keepLogs(ctx context.Context) {
	_ = m.a.srv.Update(ctx, func(tx state.Tx) error {
		ids, err := loadIndex(tx, "operations")
		if err == nil {
			m.logs.keep(ids)
		}
		return err
	})
}

func (m *manager) nextOperation(ctx context.Context) (*apppb.AgentOperation, error) {
	var next *apppb.AgentOperation
	err := m.a.srv.Update(ctx, func(tx state.Tx) error {
		ops, err := loadOperations(tx)
		if err != nil {
			return err
		}
		for _, op := range ops {
			if op.GetPhase() == apppb.AgentPhase_AGENT_PHASE_WAITING {
				next = op
				return nil
			}
		}
		return nil
	})
	return next, err
}

// move saves op in phase p, unless it may not go there from where it is
// now, as when it was canceled meanwhile; it says whether it moved.
func (m *manager) move(ctx context.Context, op *apppb.AgentOperation, p apppb.AgentPhase, code, msg string) bool {
	moved := false
	err := m.a.srv.Update(ctx, func(tx state.Tx) error {
		cur, err := loadOperation(tx, op.GetId())
		if err != nil || cur == nil || !agentops.CanMove(cur.GetPhase(), p) {
			return err
		}
		next := proto.Clone(op).(*apppb.AgentOperation)
		if agentops.Final(p) {
			endOperation(next, p, code, msg)
		} else {
			next.Phase = p
			next.Wait, next.WaitingFor = nil, 0
			if p == apppb.AgentPhase_AGENT_PHASE_RUNNING {
				next.StartedMs = time.Now().UnixMilli()
			}
		}
		if err := saveOperation(tx, next); err != nil {
			return err
		}
		if agentops.Final(p) {
			if err := m.a.agentOperationFinished(tx, next); err != nil {
				return err
			}
		}
		proto.Reset(op)
		proto.Merge(op, next)
		moved = true
		return nil
	})
	return err == nil && moved
}

// operate runs op: once its requester is still a member and its agent
// unchanged, it waits for background work, drains turns, runs the
// installer, looks for the program it installed, and lets the agent go,
// to run as a new generation if its program changed.
func (m *manager) operate(ctx context.Context, op *apppb.AgentOperation) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	m.mu.Lock()
	m.stops[op.GetId()] = stop
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.stops, op.GetId())
		m.mu.Unlock()
	}()
	fail := func(code, msg string) {
		phase := apppb.AgentPhase_AGENT_PHASE_FAILED
		if code == "canceled" {
			phase = apppb.AgentPhase_AGENT_PHASE_CANCELED
		}
		m.move(context.WithoutCancel(ctx), op, phase, code, msg)
	}
	if !m.a.stillMember(op.GetRequester()) {
		fail("forbidden", "the device that asked is no longer one of the Network's")
		return
	}
	c, r, method, before, err := m.subject(ctx, op)
	if errors.Is(err, errOperationEnded) {
		return
	}
	if err != nil && ctx.Err() != nil {
		fail("canceled", "canceled before it started")
		return
	}
	if err != nil {
		fail("conflict", err.Error())
		return
	}
	// Every agent running the installation changed is held, and nothing
	// is started from it while the installer may change it.
	uses := func(gen *generation) bool {
		return gen.ID == op.GetAgent() || op.GetInstallation() != "" && gen.Installation == op.GetInstallation()
	}
	m.reconciling.Lock()
	agents := []string{op.GetAgent()}
	for _, gen := range m.a.gens.all() {
		if gen.ID != op.GetAgent() && uses(gen) {
			agents = append(agents, gen.ID)
		}
	}
	done := m.changing(agents, op.GetInstallation())
	m.reconciling.Unlock()
	curs, err := m.drain(ctx, op, agents, uses)
	if err != nil {
		done()
		if ctx.Err() != nil {
			slog.Info("agent operation canceled while waiting", "operation", op.GetId(), "agent", op.GetAgent())
			fail("canceled", "canceled while it waited")
			m.reconcile(context.WithoutCancel(ctx))
		} else if errors.Is(err, errBackgroundInit) {
			fail("background_init_failed", err.Error())
		} else if errors.Is(err, errBackground) {
			fail("background_check_failed", err.Error())
		} else {
			fail("conflict", err.Error())
		}
		return
	}
	// The new program runs before the turns that waited start, and
	// before a success is shown.
	reconciled := false
	defer func() {
		done()
		if !reconciled {
			m.reconcile(context.WithoutCancel(ctx))
		}
		for _, cur := range curs {
			if !cur.owned {
				continue
			}
			m.a.mu.Lock()
			delete(m.a.replacing, cur.ID)
			m.a.mu.Unlock()
			m.a.lifted(cur.ID)
		}
	}()
	for _, cur := range curs {
		m.rest(ctx, cur)
	}
	dir, err := os.MkdirTemp("", "vandra-install-*")
	if err != nil {
		fail("exited", err.Error())
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()
	plan, err := m.plan(ctx, op, r, method, before.Installation, dir)
	if err != nil && ctx.Err() != nil {
		fail("canceled", "canceled before its installer ran")
		return
	}
	if err != nil {
		var f *agentops.Failure
		if errors.As(err, &f) {
			fail(f.Code, f.Message)
		} else {
			fail("unsupported", err.Error())
		}
		return
	}
	if plan.Cleanup != nil {
		defer plan.Cleanup()
	}
	op.Version = plan.Version
	// A cancel while it planned ends it here; the moves themselves are
	// not cut short by one, which would leave it neither run nor ended.
	if ctx.Err() != nil {
		fail("canceled", "canceled before its installer ran")
		return
	}
	if !m.move(context.WithoutCancel(ctx), op, apppb.AgentPhase_AGENT_PHASE_RUNNING, "", "") {
		return
	}
	out := m.logs.open(op.GetId(), netroute.Logins(plan.Spec.Env))
	for _, note := range plan.Notes {
		_, _ = out.Write([]byte("Vandra: " + note + "\n"))
	}
	err = agentops.Run(ctx, plan.Spec, out)
	out.end()
	if err != nil {
		var f *agentops.Failure
		code, msg := "exited", err.Error()
		if errors.As(err, &f) {
			code, msg = f.Code, f.Message
		}
		if code == "exited" && out.denied() {
			code, msg = "prefix_not_writable", "its usual place is not writable by this Node's user"
		}
		// What the installer said last says why, as "exit status 1"
		// does not.
		if said := out.tail(); said != "" && (code == "exited" || code == "timeout") {
			msg += ": " + said
		}
		fail(code, msg)
		return
	}
	// It installed: a cancel now comes too late.
	if !m.move(context.WithoutCancel(ctx), op, apppb.AgentPhase_AGENT_PHASE_VERIFYING, "", "") {
		return
	}
	verify := context.WithoutCancel(ctx)
	obs, err := m.find(verify, m.query(c))
	if err != nil || !installed(op, before, obs) {
		m.move(verify, op, apppb.AgentPhase_AGENT_PHASE_FAILED, "not_found", notInstalled(op, before.Installation, obs, out.tail()))
		return
	}
	done()
	m.reconcile(verify)
	reconciled = true
	m.move(verify, op, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED, "", "")
	slog.Info("agent operation succeeded", "agent", op.GetAgent(), "action", op.GetAction().String())
}

// errOperationEnded is an operation that ended before its runner took it.
var errOperationEnded = errors.New("the operation has ended")

// subject is what op acts on, as it is now: its agent's row, recipe and
// method, and the program an update replaces, none for an install. It
// fails if the agent changed since op was asked, and with
// errOperationEnded if op ended since the runner read it.
func (m *manager) subject(ctx context.Context, op *apppb.AgentOperation) (*apppb.AgentConfig, agentcatalog.Recipe, agentcatalog.Method, agentfind.Observation, error) {
	var c *apppb.AgentConfig
	var none agentfind.Observation
	err := m.a.srv.Update(ctx, func(tx state.Tx) error {
		// A cancel between reading the queue and registering op's stop
		// function ended it with no runner to stop; one after finds it.
		cur, err := loadOperation(tx, op.GetId())
		if err != nil {
			return err
		}
		if cur == nil || cur.GetPhase() != apppb.AgentPhase_AGENT_PHASE_WAITING {
			return errOperationEnded
		}
		c, err = changeable(tx, op.GetAgent(), op.GetRevision())
		return err
	})
	if err != nil {
		return nil, agentcatalog.Recipe{}, agentcatalog.Method{}, none, err
	}
	r, _ := m.recipe(c.GetRecipe())
	method, ok := methodFor(r, op.GetMethod())
	if !ok {
		return nil, r, method, none, errors.New("its recipe no longer installs it that way")
	}
	if op.GetAction() != apppb.AgentAction_AGENT_ACTION_UPDATE {
		return c, r, method, none, nil
	}
	o := m.observation(op.GetAgent(), op.GetInstallation())
	if o == nil {
		return nil, r, method, none, errors.New("the installation to update is gone")
	}
	return c, r, method, *o, nil
}

// rest ends gen, drained, before its program is replaced: its plugin
// stops the processes it keeps between turns, none running one, as a
// program running may not be replaced (Windows refuses to). The next turn
// starts, or follows its session, on the generation the manager starts
// afterwards, however the operation ends.
func (m *manager) rest(ctx context.Context, gen *generation) {
	if !gen.owned {
		return
	}
	if r, ok := as[Resting](gen.Agent); ok {
		stop, cancel := context.WithTimeout(ctx, restTimeout)
		if err := r.StopResting(stop); err != nil {
			slog.Warn("agent processes not all stopped before an update", "agent", gen.ID, "error", err)
		}
		cancel()
	}
	m.mu.Lock()
	delete(m.launched, gen.ID)
	m.mu.Unlock()
	m.a.gens.stopped(gen)
	m.a.transcripts.forgetAgent(gen.Agent)
	m.a.removeGeneration(ctx, gen)
	if c, ok := gen.Agent.(interface{ Close() }); ok {
		c.Close()
	}
}

// taskedOf counts the sessions of agent with background tasks running:
// shown with some, or run by a process that lists some. It fails where
// neither has any as far as could be learned, and not all could.
func (a *App) taskedOf(ctx context.Context, agent string) (int, error) {
	listed, err := a.listingTasks(ctx, agent)
	n := len(listed)
	if tasked := a.tasked.Load(); tasked != nil && len(*tasked) > 0 {
		err = errors.Join(err, a.srv.Update(ctx, func(tx state.Tx) error {
			n = len(listed)
			for id := range *tasked {
				if _, ok := listed[id]; ok {
					continue
				}
				if s, err := loadSession(tx, id); err == nil && s.GetAgent() == agent {
					n++
				}
			}
			return nil
		}))
	}
	if n > 0 {
		return n, nil
	}
	return 0, err
}

// listingTasks are the sessions whose process says that it has background
// tasks at work, of the generations of agent; err says not all were asked.
func (a *App) listingTasks(ctx context.Context, agent string) (out map[string]struct{}, err error) {
	ctx, cancel := context.WithTimeout(ctx, processesAsk)
	defer cancel()
	out = map[string]struct{}{}
	for _, gen := range a.gens.running() {
		r, ok := as[Running](gen.Agent)
		if gen.ID != agent || !ok {
			continue
		}
		procs, failed := r.Processes(ctx)
		if failed != nil {
			err = errors.Join(err, failed)
			continue
		}
		for id, p := range procs {
			if p.Tasks {
				out[id] = struct{}{}
			}
		}
	}
	return out, err
}

// notInstalled says why obs, found after op's installer ended, hold
// nothing it installed, with the last the installer said.
func notInstalled(op *apppb.AgentOperation, before *apppb.AgentInstallation, obs []agentfind.Observation, said string) string {
	msg := "the installer ended, but no program of the agent was found"
	if op.GetAction() == apppb.AgentAction_AGENT_ACTION_UPDATE {
		msg = "the installer ended, but " + before.GetPath() + " is gone"
		for _, o := range obs {
			if o.Installation.GetId() != before.GetId() {
				continue
			}
			v := o.Installation.GetVersion()
			msg = "the installer ended, but " + before.GetPath() + " is still " + v
			if op.GetVersion() != "" && op.GetVersion() != "latest" && op.GetVersion() != v {
				msg += ", not " + op.GetVersion()
			}
			break
		}
	}
	if said != "" {
		msg += "; the installer said: " + said
	}
	return msg
}

// installed says obs, found after op's installer ended, hold what it
// installed: an available program, for an update one other than before.
// A program replaced in place, as agy replaces its own, keeps its target,
// and one never asked its version has none: its fingerprint changes.
func installed(op *apppb.AgentOperation, before agentfind.Observation, obs []agentfind.Observation) bool {
	return slices.ContainsFunc(obs, func(o agentfind.Observation) bool {
		in := o.Installation
		if in.GetAvailability() != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
			return false
		}
		if op.GetAction() != apppb.AgentAction_AGENT_ACTION_UPDATE {
			return true
		}
		was := before.Installation
		return in.GetId() == was.GetId() && (o.Fingerprint != before.Fingerprint || in.GetVersion() != was.GetVersion() || in.GetTarget() != was.GetTarget())
	})
}

// ReserveUpdate reserves the Node's own update, a manual or a required
// one: it fails with ErrAgentsInstalling while an install or update of an
// agent has not ended, and while the reservation is held no agent install
// or update is admitted. Both are decided in one transaction, under the
// lock every command's runs under, so neither slips in between.
func (a *App) ReserveUpdate(ctx context.Context) (release func(), err error) {
	err = a.update(ctx, func(tx state.Tx) error {
		ops, err := loadOperations(tx)
		if err != nil {
			return err
		}
		for _, o := range ops {
			if !agentops.Final(o.GetPhase()) {
				return ErrAgentsInstalling
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.updateReserved {
			return ErrUpdateReserved
		}
		a.updateReserved = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			a.mu.Lock()
			a.updateReserved = false
			a.mu.Unlock()
		})
	}, nil
}

// cancelOperations cancels every install or update of an agent not ended,
// for an update of the Node asked with force, and waits until each has
// ended or ctx ends. One verifying has installed and cannot be canceled;
// it is waited for.
func (a *App) cancelOperations(ctx context.Context) error {
	if a.mgr == nil {
		return nil
	}
	t := time.NewTicker(drainEvery)
	defer t.Stop()
	canceled := map[string]bool{}
	for {
		open := 0
		err := a.srv.Update(ctx, func(tx state.Tx) error {
			ops, err := loadOperations(tx)
			if err != nil {
				return err
			}
			for _, o := range ops {
				if agentops.Final(o.GetPhase()) {
					continue
				}
				open++
				if canceled[o.GetId()] || o.GetPhase() == apppb.AgentPhase_AGENT_PHASE_VERIFYING {
					continue
				}
				if err := a.mgr.Cancel(tx, Origin{}, &apppb.CancelAgentOperation{Id: o.GetId()}); err != nil {
					return err
				}
				canceled[o.GetId()] = true
			}
			return nil
		})
		if err != nil || open == 0 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func (a *App) updateReservedNow() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.updateReserved
}
