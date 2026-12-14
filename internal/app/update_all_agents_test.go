package app

import (
	"bytes"
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

// #7892: Update all submits one agent.update per installation. A resident
// Monitor in one Claude session must not strand any Claude session.
func TestUpdateAllWithResidentClaudeMonitor(t *testing.T) {
	f, machine, in := newInstalling(t, "true")
	const other = "sessionbbbbbbbbbbbbbbbbbba"
	const claudeInst = "cccccccccccccccc"
	const agent = "claude"
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: agent, Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	install := func(name, id, version string) {
		machine.install(name, id, version)
		machine.mu.Lock()
		defer machine.mu.Unlock()
		inst := machine.programs[name][0].Installation
		inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, version, "/opt/"+name+"/lib/node_modules/alpha/cli.js"
	}
	install(agent, claudeInst, "1.0.0")
	install("alpha", alphaInst, "1.0.0")
	f.app.mgr.reconcile(f.ctx)
	old := f.app.gens.currentOf(agent).Agent.(*gate)
	for _, id := range []string{sid, other} {
		f.must("session.create", &apppb.CreateSession{Agent: agent, Id: id, Title: "t", Cwd: t.TempDir()})
	}
	var monitor atomic.Bool
	monitor.Store(true)
	f.app.mgr.tasks = func(_ context.Context, name string) int {
		if name == agent && monitor.Load() {
			return 1
		}
		return 0
	}
	in.before = func() {
		if monitor.Load() {
			t.Error("installer ran while the Monitor was active")
		}
		if gateForTest(f.app, agent) != nil {
			t.Error("lease gate remained held into installation")
		}
		if f.operation(op1).GetPhase() == apppb.AgentPhase_AGENT_PHASE_WAITING {
			install(agent, claudeInst, "2.0.0")
		} else {
			install("alpha", alphaInst, "2.0.0")
		}
	}
	for _, up := range []*apppb.UpdateAgent{
		{OperationId: op1, Agent: agent, ExpectedRevision: 1, Installation: claudeInst},
		{OperationId: op2, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst},
	} {
		if err := f.manage("agent.update", member, up); err != nil {
			t.Fatal(err)
		}
	}
	waitForBlocker(t, f)
	if op := f.operation(op1); op.GetPhase() != apppb.AgentPhase_AGENT_PHASE_WAITING || op.GetWaitingFor() != 1 {
		t.Fatalf("missing Monitor wait count: %v", op)
	}
	page, err := f.app.mgr.logs.ReadLog(f.ctx, member, operationLogPrefix+op1, 0, 100, 1<<20)
	if err != nil || !bytes.Contains(bytes.Join(page.Entries, nil), []byte("background work (sessions: 1")) {
		t.Errorf("missing background wait reason: %q, %v", page.Entries, err)
	}
	if gateForTest(f.app, agent) != nil {
		t.Error("Update all held the Claude gate during a resident Monitor")
	}
	for _, id := range []string{sid, other} {
		f.must("session.send", &apppb.SendMessage{SessionId: id, Text: id})
		select {
		case got := <-old.started:
			if got != id {
				t.Fatalf("unexpected turn %q", got)
			}
			old.release <- nil
			f.waitIdle(id)
		case <-time.After(time.Second):
			t.Errorf("session %s stuck before dispatch", id)
			f.must("turn.cancel", &apppb.CancelTurn{SessionId: id})
		}
	}
	if len(in.planned) != 0 {
		t.Fatal("premature installation")
	}
	monitor.Store(false)
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
	f.waitPhase(op2, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
}

func gateForTest(a *App, id string) <-chan struct{} {
	a.gens.mu.Lock()
	defer a.gens.mu.Unlock()
	return a.gens.gates[id]
}

func waitForBlocker(t *testing.T, f *fixture) {
	t.Helper()
	for f.operation(op1).GetWaitingFor() == 0 {
		select {
		case <-f.ctx.Done():
			t.Fatal("no wait reason published")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// A long lease must not monopolize dispatch until its owner finishes.
func TestUpdateBoundsFinalLeaseDrain(t *testing.T) {
	f, machine, _ := newInstalling(t, "true")
	machine.install("alpha", alphaInst, "1")
	machine.mu.Lock()
	inst := machine.programs["alpha"][0].Installation
	inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, "1.0.0", "/opt/lib/node_modules/alpha/cli.js"
	machine.mu.Unlock()
	f.app.mgr.reconcile(f.ctx)
	old := machine.gate(0)
	f.must("session.create", &apppb.CreateSession{Agent: "alpha", Id: sid, Title: "t", Cwd: t.TempDir()})
	l, err := f.app.gens.acquire(f.ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	defer l.release()
	start := time.Now()
	if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
		t.Fatal(err)
	}
	waitForBlocker(t, f)
	gate := gateForTest(f.app, "alpha")
	f.must("session.send", send("continue"))
	const limit = 3 * time.Second
	if gate != nil {
		select {
		case <-gate:
		case <-time.After(time.Until(start.Add(limit))):
			t.Fatal("update held the gate longer than three seconds")
		}
	}
	select {
	case <-old.started:
		old.release <- nil
	case <-time.After(time.Until(start.Add(limit))):
		t.Fatal("long lease starved dispatch")
	}
	f.waitIdle(sid)
	if err := f.manage("agent.cancelOperation", member, &apppb.CancelAgentOperation{Id: op1}); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_CANCELED)
}
