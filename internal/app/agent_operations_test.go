package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/app/internal/agentfind"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/app/internal/netroute"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	op1       = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	op2       = "bbbbbbbbbbbbbbbbbbbbbbbbba"
	alphaInst = "aaaaaaaaaaaaaaaa"
)

// installer plans each operation as script, run by sh, after before.
type installer struct {
	script  string
	before  func()
	planned chan *apppb.AgentOperation
}

func (in *installer) plan(_ context.Context, op *apppb.AgentOperation, _ agentcatalog.Recipe, _ agentcatalog.Method, _ *apppb.AgentInstallation, dir string) (plannedOperation, error) {
	in.planned <- proto.Clone(op).(*apppb.AgentOperation)
	if in.before != nil {
		in.before()
	}
	return plannedOperation{Spec: agentops.Spec{Argv: []string{"/bin/sh", "-c", in.script}, Dir: dir}, Version: "2.0.0"}, nil
}

// newInstalling is a managed fixture whose member device asks, alpha
// added, and whose installer runs script.
func newInstalling(t *testing.T, script string) (*fixture, *fakeMachine, *installer) {
	f, machine := newManaged(t)
	in := &installer{script: script, planned: make(chan *apppb.AgentOperation, 8)}
	f.app.mgr.plan = in.plan
	devices := newFakeDevices()
	devices.stand("0100000000000000000000000000000000000000000000000000000000000000", "member")
	f.app.Devices = devices
	return f, machine, in
}

func (f *fixture) operation(id string) *apppb.AgentOperation {
	f.t.Helper()
	b, ok := f.rows(agentOperations)[id]
	if !ok {
		return nil
	}
	op := &apppb.AgentOperation{}
	if err := proto.Unmarshal(b, op); err != nil {
		f.t.Fatal(err)
	}
	return op
}

// waitPhase waits for operation id to reach phase.
func (f *fixture) waitPhase(id string, phase apppb.AgentPhase) *apppb.AgentOperation {
	f.t.Helper()
	for {
		op := f.operation(id)
		if op.GetPhase() == phase {
			return op
		}
		if f.ctx.Err() != nil {
			f.t.Fatalf("operation stays %v: %v", op.GetPhase(), op)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAnInstallRunsAndItsAgentStartsFromWhatItInstalled(t *testing.T) {
	f, machine, in := newInstalling(t, "echo added 1 package")
	in.before = func() { machine.install("alpha", alphaInst, "1") }
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.rejectManage("unsupported", "agent.install", &apppb.InstallAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_HOMEBREW})
	if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM, UserPrefix: true}); err != nil {
		t.Fatal(err)
	}
	if op := <-in.planned; op.GetPrefix() == "" {
		t.Fatal("an install asked with a user prefix was planned without one")
	}
	op := f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
	if op.GetVersion() != "2.0.0" || op.GetStartedMs() == 0 || op.GetEndedMs() == 0 {
		t.Fatalf("succeeded as %v", op)
	}
	if !f.offers("alpha") {
		t.Fatal("the agent installed does not run")
	}
	page, err := f.app.mgr.logs.ReadLog(f.ctx, member, operationLogPrefix+op1, 0, 100, 1<<20)
	if err != nil || len(page.Entries) == 0 || string(page.Entries[0]) != "added 1 package\n" {
		t.Fatalf("output %q, %v", page.Entries, err)
	}
}

func TestAnUpdateWaitsForTheAgentsTurnsAndTheNextRunsOnTheNewProgram(t *testing.T) {
	f, machine, in := newInstalling(t, "true")
	machine.install("alpha", alphaInst, "1")
	machine.mu.Lock()
	inst := machine.programs["alpha"][0].Installation
	inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, "1.0.0", "/opt/lib/node_modules/alpha/cli.js"
	machine.mu.Unlock()
	f.app.mgr.reconcile(f.ctx)
	old := machine.gate(0)
	f.must("session.create", &apppb.CreateSession{Agent: "alpha", Id: sid, Title: "t", Cwd: t.TempDir()})
	f.must("session.send", send("hello"))
	if got := <-old.started; got != "hello" {
		t.Fatalf("turn got %q", got)
	}
	in.before = func() {
		machine.install("alpha", alphaInst, "2")
		machine.mu.Lock()
		next := machine.programs["alpha"][0].Installation
		next.Method, next.Writable, next.Version, next.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, "2.0.0", "/opt/lib/node_modules/alpha/cli.js"
		machine.mu.Unlock()
	}
	if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
		t.Fatal(err)
	}
	for f.operation(op1).GetWaitingFor() != 1 && f.ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-in.planned:
		t.Fatal("the installer ran under a running turn")
	default:
	}
	f.must("session.send", send("queued"))
	old.release <- nil
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
	next := machine.gate(1)
	select {
	case got := <-next.started:
		if got != "queued" {
			t.Fatalf("next turn got %q", got)
		}
	case <-f.ctx.Done():
		t.Fatal("the turn asked during the update did not run on the new program")
	}
	next.release <- nil
	f.waitIdle(sid)
}

func TestCancelingAnInstallStopsItsInstaller(t *testing.T) {
	f, _, in := newInstalling(t, "sleep 60")
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{op1, op2} {
		if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: id, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM}); err != nil {
			t.Fatal(err)
		}
	}
	<-in.planned
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_RUNNING)
	if err := f.manage("agent.cancelOperation", member, &apppb.CancelAgentOperation{Id: op2}); err != nil {
		t.Fatal(err)
	}
	if op := f.operation(op2); op.GetPhase() != apppb.AgentPhase_AGENT_PHASE_CANCELED {
		t.Fatalf("a waiting operation canceled stays %v", op.GetPhase())
	}
	if err := f.manage("agent.cancelOperation", member, &apppb.CancelAgentOperation{Id: op1}); err != nil {
		t.Fatal(err)
	}
	if op := f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_CANCELED); op.GetError().GetCode() != "canceled" {
		t.Fatalf("canceled as %v", op.GetError())
	}
}

func TestAnInstallerRefusedItsPlaceFailsSoAUserPrefixCanBeOffered(t *testing.T) {
	f, _, _ := newInstalling(t, "echo 'npm error code EACCES' >&2; exit 243")
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM}); err != nil {
		t.Fatal(err)
	}
	if op := f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_FAILED); op.GetError().GetCode() != "prefix_not_writable" {
		t.Fatalf("failed as %v", op.GetError())
	}
}

func TestAnOperationOfADeviceNoLongerAMemberNeverRuns(t *testing.T) {
	f, _, in := newInstalling(t, "true")
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.app.Devices = newFakeDevices()
	if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM}); err != nil {
		t.Fatal(err)
	}
	if op := f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_FAILED); op.GetError().GetCode() != "forbidden" {
		t.Fatalf("failed as %v", op.GetError())
	}
	if len(in.planned) != 0 {
		t.Fatal("the installer of a revoked device was planned")
	}
}

func TestOperationsTheLastNodeRanAreInterruptedNotRunAgain(t *testing.T) {
	f, _, _ := newInstalling(t, "true")
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return saveOperation(tx, &apppb.AgentOperation{Id: op1, Agent: "alpha", Phase: apppb.AgentPhase_AGENT_PHASE_RUNNING})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.app.mgr.recoverOperations(f.ctx); err != nil {
		t.Fatal(err)
	}
	if op := f.operation(op1); op.GetPhase() != apppb.AgentPhase_AGENT_PHASE_INTERRUPTED {
		t.Fatalf("recovered as %v", op.GetPhase())
	}
}

// closingGate records that it was closed.
type closingGate struct {
	*gate
	closed *atomic.Bool
}

func (g closingGate) Close() { g.closed.Store(true) }

func TestAnUpdateWaitsForBackgroundTasksThenStopsTheIdleAgent(t *testing.T) {
	var tasks atomic.Int32
	closed := &atomic.Bool{}
	in := &installer{script: "true", planned: make(chan *apppb.AgentOperation, 8)}
	f, machine := newManagedWith(t, func(m *manager, machine *fakeMachine) {
		m.plan = in.plan
		m.tasks = func(context.Context, string) (int, error) { return int(tasks.Load()), nil }
		machine.wrap = func(g *gate) Agent { return closingGate{g, closed} }
	})
	devices := newFakeDevices()
	devices.stand("0100000000000000000000000000000000000000000000000000000000000000", "member")
	f.app.Devices = devices
	machine.install("alpha", alphaInst, "1")
	machine.mu.Lock()
	inst := machine.programs["alpha"][0].Installation
	inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, "1.0.0", "/opt/lib/node_modules/alpha/cli.js"
	machine.mu.Unlock()
	f.app.mgr.reconcile(f.ctx)
	// A session of alpha's has a command running in the background.
	tasks.Store(1)
	in.before = func() {
		if !closed.Load() {
			t.Error("the installer ran while the agent's idle processes ran")
		}
		machine.install("alpha", alphaInst, "2")
		machine.mu.Lock()
		next := machine.programs["alpha"][0].Installation
		next.Method, next.Writable, next.Version, next.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, "2.0.0", "/opt/lib/node_modules/alpha/cli.js"
		machine.mu.Unlock()
	}
	if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
		t.Fatal(err)
	}
	for f.operation(op1).GetWaitingFor() != 1 && f.ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(2 * drainEvery)
	if op := f.operation(op1); op.GetPhase() != apppb.AgentPhase_AGENT_PHASE_WAITING || len(in.planned) != 0 || closed.Load() {
		t.Fatalf("the update went on under a background task: %v", op)
	}
	tasks.Store(0)
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
	if !closed.Load() || !f.offers("alpha") {
		t.Fatal("the agent was not stopped and started again around the update")
	}
}

// restingGate keeps processes between turns, until told to stop them.
type restingGate struct {
	*gate
	resting *atomic.Bool
}

func (g restingGate) StopResting(context.Context) error {
	g.resting.Store(false)
	return nil
}

func TestAnUpdateStopsWhatTheAgentKeepsBetweenTurnsAndTheNextTurnRunsTheNewProgram(t *testing.T) {
	resting := &atomic.Bool{}
	in := &installer{script: "true", planned: make(chan *apppb.AgentOperation, 8)}
	f, machine := newManagedWith(t, func(m *manager, machine *fakeMachine) {
		m.plan = in.plan
		machine.wrap = func(g *gate) Agent { resting.Store(true); return restingGate{g, resting} }
	})
	devices := newFakeDevices()
	devices.stand("0100000000000000000000000000000000000000000000000000000000000000", "member")
	f.app.Devices = devices
	npm := func(fingerprint, version string) {
		machine.install("alpha", alphaInst, fingerprint)
		machine.mu.Lock()
		inst := machine.programs["alpha"][0].Installation
		inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, version, "/opt/lib/node_modules/alpha/cli.js"
		machine.mu.Unlock()
	}
	npm("1", "1.0.0")
	f.app.mgr.reconcile(f.ctx)
	f.must("session.create", &apppb.CreateSession{Agent: "alpha", Id: sid, Title: "t", Cwd: t.TempDir()})
	in.before = func() {
		if resting.Load() {
			t.Error("the installer ran while the agent kept processes between turns")
		}
		npm("2", "2.0.0")
	}
	if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
	f.must("session.send", send("after"))
	select {
	case got := <-machine.gate(1).started:
		if got != "after" {
			t.Fatalf("turn got %q", got)
		}
	case <-f.ctx.Done():
		t.Fatal("the next turn did not run on the new program")
	}
	machine.gate(1).release <- nil
	f.waitIdle(sid)
}

func TestNothingStartsFromAProgramWhileItsInstallerRuns(t *testing.T) {
	f, machine, in := newInstalling(t, "true")
	npm := func(fingerprint, version string) {
		machine.install("alpha", alphaInst, fingerprint)
		machine.mu.Lock()
		inst := machine.programs["alpha"][0].Installation
		inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, version, "/opt/lib/node_modules/alpha/cli.js"
		machine.mu.Unlock()
	}
	npm("1", "1.0.0")
	f.app.mgr.reconcile(f.ctx)
	in.before = func() {
		// Half replaced, and a tick or a refresh looks again.
		npm("2", "2.0.0")
		machine.mu.Lock()
		asked := len(machine.queries)
		machine.mu.Unlock()
		f.app.mgr.reconcile(f.ctx)
		machine.mu.Lock()
		defer machine.mu.Unlock()
		if len(machine.launches) != 1 || len(machine.queries) != asked {
			t.Errorf("reconcile ran the program under its installer: %d started, %d looked at", len(machine.launches), len(machine.queries)-asked)
		}
	}
	if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
	if machine.started() != 2 || !f.offers("alpha") {
		t.Fatalf("%d started after the update", machine.started())
	}
}

func TestAnUpdateWaitsForEveryAgentRunningTheInstallation(t *testing.T) {
	f, machine, in := newInstalling(t, "true")
	npm := func(agent, fingerprint, version string) {
		machine.install(agent, alphaInst, fingerprint)
		machine.mu.Lock()
		inst := machine.programs[agent][0].Installation
		inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, version, "/opt/lib/node_modules/alpha/cli.js"
		machine.mu.Unlock()
	}
	// Two agents of one recipe run the one program.
	npm("alpha", "1", "1.0.0")
	npm("other", "1", "1.0.0")
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "other", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	f.must("session.create", &apppb.CreateSession{Agent: "other", Id: sid, Title: "t", Cwd: t.TempDir()})
	f.must("session.send", send("hello"))
	running := f.app.gens.currentOf("other").Agent.(*gate)
	if got := <-running.started; got != "hello" {
		t.Fatalf("turn got %q", got)
	}
	// Its turn holds a generation since retired.
	npm("other", "1b", "1.0.0")
	f.app.mgr.reconcile(f.ctx)
	if f.app.gens.currentOf("other").Agent == Agent(running) {
		t.Fatal("the other agent was not started again")
	}
	in.before = func() { npm("alpha", "2", "2.0.0") }
	if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
		t.Fatal(err)
	}
	for f.operation(op1).GetWaitingFor() != 1 && f.ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-in.planned:
		t.Fatal("the installer ran under another agent's turn on its program")
	default:
	}
	running.release <- nil
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
	f.waitIdle(sid)
}

func TestAnOperationCanceledWhilePlannedEndsAndNeverRunsAgain(t *testing.T) {
	f, _, _ := newInstalling(t, "true")
	planned := make(chan struct{}, 8)
	// As a planner whose lookup of the newest release was cut short falls
	// back to its channel and plans all the same.
	f.app.mgr.plan = func(ctx context.Context, _ *apppb.AgentOperation, _ agentcatalog.Recipe, _ agentcatalog.Method, _ *apppb.AgentInstallation, dir string) (plannedOperation, error) {
		planned <- struct{}{}
		<-ctx.Done()
		return plannedOperation{Spec: agentops.Spec{Argv: []string{"/bin/sh", "-c", "true"}, Dir: dir}, Version: "latest"}, nil
	}
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM}); err != nil {
		t.Fatal(err)
	}
	<-planned
	if err := f.manage("agent.cancelOperation", member, &apppb.CancelAgentOperation{Id: op1}); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_CANCELED)
	time.Sleep(50 * time.Millisecond)
	if len(planned) != 0 {
		t.Fatal("the operation canceled was planned again")
	}
}

// A cancel that lands after the runner read the queue, before it
// registered a stop function, ends the operation with no runner to
// stop: the runner's copy, still waiting, must not go on to hold the
// agent's sessions and plan an installer.
func TestARunnerTakingAnOperationCanceledSinceLeavesItEnded(t *testing.T) {
	f, _, in := newInstalling(t, "true")
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	read := &apppb.AgentOperation{Id: op1, Agent: "alpha", Action: apppb.AgentAction_AGENT_ACTION_INSTALL, Method: apppb.InstallMethod_INSTALL_METHOD_NPM, Requester: member.Key[:], Revision: 1, Phase: apppb.AgentPhase_AGENT_PHASE_WAITING}
	canceled := proto.Clone(read).(*apppb.AgentOperation)
	endOperation(canceled, apppb.AgentPhase_AGENT_PHASE_CANCELED, "canceled", "canceled before it started")
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return saveOperation(tx, canceled) }); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.operate(f.ctx, read)
	select {
	case <-in.planned:
		t.Fatal("an operation canceled before its runner took it was planned")
	default:
	}
	if op := f.operation(op1); op.GetPhase() != apppb.AgentPhase_AGENT_PHASE_CANCELED || op.GetError().GetMessage() != "canceled before it started" {
		t.Fatalf("operation became %v", op)
	}
}

func TestANodeUpdateAndAnAgentInstallNeverRunTogether(t *testing.T) {
	f, _, _ := newInstalling(t, "sleep 60")
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	ask := func(id string) error {
		return f.manage("agent.install", member, &apppb.InstallAgent{OperationId: id, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM})
	}
	// Reserved, the update has not begun: nothing says it downloads yet,
	// and no install is admitted all the same.
	release, err := f.app.ReserveUpdate(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.rejectManage("updating", "agent.install", &apppb.InstallAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM})
	if _, err := f.app.ReserveUpdate(f.ctx); !errors.Is(err, ErrUpdateReserved) {
		t.Fatalf("a second update reserved: %v", err)
	}
	release()
	// Each asking at once, as many times over: never both are let in.
	for i := range 20 {
		id := strings.Repeat("a", 24) + string(rune('a'+i)) + "b"
		var wg sync.WaitGroup
		var installErr, reserveErr error
		var undo func()
		wg.Go(func() { installErr = ask(id) })
		wg.Go(func() { undo, reserveErr = f.app.ReserveUpdate(f.ctx) })
		wg.Wait()
		if (installErr == nil) == (reserveErr == nil) {
			t.Fatalf("round %d: install %v, update %v", i, installErr, reserveErr)
		}
		if reserveErr == nil {
			undo()
			continue
		}
		if !errors.Is(reserveErr, ErrAgentsInstalling) {
			t.Fatalf("round %d: update refused as %v", i, reserveErr)
		}
		if err := f.manage("agent.cancelOperation", member, &apppb.CancelAgentOperation{Id: id}); err != nil {
			t.Fatal(err)
		}
		f.waitPhase(id, apppb.AgentPhase_AGENT_PHASE_CANCELED)
	}
}

func TestAnInstallationIsCalledUpdatableOnlyWhereAnUpdateCanRun(t *testing.T) {
	f, machine := newManaged(t)
	inst := func(id string, method apppb.InstallMethod, writable bool) agentfind.Observation {
		return agentfind.Observation{Installation: &apppb.AgentInstallation{
			Id: id, Path: "/opt/bin/alpha", Target: "/opt/lib/node_modules/alpha/cli.js", Method: method,
			Writable: writable, Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE,
		}, Fingerprint: id}
	}
	machine.mu.Lock()
	machine.programs["alpha"] = []agentfind.Observation{
		inst("aaaaaaaaaaaaaaaa", apppb.InstallMethod_INSTALL_METHOD_NPM, true),
		inst("bbbbbbbbbbbbbbbb", apppb.InstallMethod_INSTALL_METHOD_NPM, false),
		// The catalog's alpha has no native method: it updates itself.
		inst("cccccccccccccccc", apppb.InstallMethod_INSTALL_METHOD_NATIVE, true),
	}
	machine.mu.Unlock()
	f.app.mgr.reconcile(f.ctx)
	var row apppb.AgentInstallations
	if err := proto.Unmarshal(f.rows(agentInstallations)["alpha"], &row); err != nil {
		t.Fatal(err)
	}
	var got []bool
	var why []string
	for _, c := range row.GetCandidates() {
		got = append(got, c.GetUpdatable())
		why = append(why, c.GetUpdateProblem())
	}
	if !slices.Equal(got, []bool{true, false, false}) {
		t.Fatalf("updatable %v", got)
	}
	// Where it cannot, the person is told why.
	if !slices.Equal(why, []string{"", "it is installed where this Node's user cannot write", "it updates itself"}) {
		t.Fatalf("why not %q", why)
	}
}

// An installer that fails says why in its own words: "exit status 1"
// alone tells the person nothing.
func TestAFailedInstallerSaysWhatItPrintedLast(t *testing.T) {
	f, _, _ := newInstalling(t, "echo 'fetching'; echo; echo 'npm error code ETARGET' >&2; echo 'npm error notarget No matching version found for alpha@2.0.0.' >&2; exit 1")
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM}); err != nil {
		t.Fatal(err)
	}
	e := f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_FAILED).GetError()
	if e.GetCode() != "exited" || !strings.HasSuffix(e.GetMessage(), ": fetching · npm error code ETARGET · npm error notarget No matching version found for alpha@2.0.0.") {
		t.Fatalf("failed as %v", e)
	}
}

func TestAnUpdateThatChangedNothingSaysSo(t *testing.T) {
	before := &apppb.AgentInstallation{Id: alphaInst, Path: "/opt/bin/alpha", Version: "1.0.0"}
	op := &apppb.AgentOperation{Action: apppb.AgentAction_AGENT_ACTION_UPDATE, Version: "1.2.0"}
	obs := []agentfind.Observation{{Installation: &apppb.AgentInstallation{Id: alphaInst, Path: "/opt/bin/alpha", Version: "1.0.0"}}}
	if got := notInstalled(op, before, obs, "up to date"); got != "the installer ended, but /opt/bin/alpha is still 1.0.0, not 1.2.0; the installer said: up to date" {
		t.Fatalf("said %q", got)
	}
}

// A program an update replaced in place, at the same path and target and
// never asked its version, as a locate-only agent is, has updated.
func TestAnUpdateReplacingTheProgramInPlaceSucceeds(t *testing.T) {
	f, machine, in := newInstalling(t, "true")
	program := func(fingerprint string) {
		machine.mu.Lock()
		defer machine.mu.Unlock()
		machine.programs["alpha"] = []agentfind.Observation{{Installation: &apppb.AgentInstallation{
			Id: alphaInst, Path: "/opt/bin/alpha", Target: "/opt/lib/node_modules/alpha/cli.js", Method: apppb.InstallMethod_INSTALL_METHOD_NPM,
			Writable: true, Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE,
		}, Fingerprint: fingerprint}}
	}
	program("cli.js 10 1")
	f.app.mgr.reconcile(f.ctx)
	in.before = func() { program("cli.js 12 2") }
	if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
}

// What an installer prints, which every device reads in its log and in
// the failure it ends with, carries no proxy login it was given, however
// its writes split the lines.
func TestAnInstallersOutputCarriesNoProxyLogin(t *testing.T) {
	logs := newOperationLogs(nil)
	l := logs.open("op", netroute.Logins([]string{"HTTPS_PROXY=http://user:s%40cret@127.0.0.1:7890"}))
	for _, w := range []string{
		"downloading\ncurl: (56) CONNECT failed via http://us", "er:s@cret@127.0.0.1:7890\n",
		"Using proxy user:s@cret@127.0.0.1:7890\n",
		// A line too long to hold, split where it would have been cut.
		strings.Repeat("x", agentops.Chunk-5) + "user:s@c", "ret@127.0.0.1:7890\n",
		"npm error at user:s%40cret@127.0.0.1:7890",
	} {
		_, _ = l.Write([]byte(w))
	}
	l.end()
	page, err := logs.ReadLog(context.Background(), member, operationLogPrefix+"op", 0, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var all string
	for _, e := range page.Entries {
		all += string(e)
	}
	said := l.tail()
	for _, s := range []string{all, said} {
		if strings.Contains(s, "cret") || !strings.Contains(s, "127.0.0.1:7890") {
			t.Fatalf("said %q", s)
		}
	}
	if !strings.Contains(all, "npm error at") || !strings.Contains(all, "is left out") {
		t.Fatalf("the long line was not left out, or the unfinished last one was lost: %q", all)
	}
}

// reservingUpdates installs nothing but takes the Node's reservation, as
// the Node's own updates do.
type reservingUpdates struct {
	fakeUpdates
	a *App
}

func (u *reservingUpdates) InstallUpdate(ctx context.Context, retry string) (UpdateInfo, error) {
	release, err := u.a.ReserveUpdate(ctx)
	if err != nil {
		return UpdateInfo{}, err
	}
	release()
	return u.fakeUpdates.InstallUpdate(ctx, retry)
}

func (u *reservingUpdates) ApplyUpdate(ctx context.Context, _ *apppb.PlannedUpdate) (UpdateInfo, error) {
	return u.InstallUpdate(ctx, "")
}

func TestAForcedNodeUpdateCancelsAnAgentInstallFirst(t *testing.T) {
	t.Run("device", func(t *testing.T) {
		testUpdateDuringInstall(t, func(f *fixture, force bool) error {
			_, err := install(t, f, force)
			return err
		})
	})
	t.Run("owner", func(t *testing.T) {
		testUpdateDuringInstall(t, func(f *fixture, force bool) error {
			_, self := f.app.self()
			_, err := f.app.inspectAndApply(f.ctx, self, true, updateConsent{force: force})
			return err
		})
	})
}

func testUpdateDuringInstall(t *testing.T, update func(*fixture, bool) error) {
	f, _, _ := newInstalling(t, "sleep 60")
	f.app.Updates = &reservingUpdates{a: f.app}
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM}); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_RUNNING)
	var r *state.Rejection
	if err := update(f, false); !errors.As(err, &r) || r.Code != "installing" {
		t.Fatalf("unforced update while an agent installs = %v", err)
	}
	if p := f.operation(op1).GetPhase(); p != apppb.AgentPhase_AGENT_PHASE_RUNNING {
		t.Fatalf("an unforced update left the install %v", p)
	}
	if err := update(f, true); err != nil {
		t.Fatalf("forced update = %v", err)
	}
	if p := f.operation(op1).GetPhase(); p != apppb.AgentPhase_AGENT_PHASE_CANCELED {
		t.Fatalf("a forced update left the install %v", p)
	}
}
