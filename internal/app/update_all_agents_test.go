package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// #7892: Update all submits one agent.update per installation. A resident
// Monitor in one Claude session must not strand any Claude session.
func TestUpdateAllWithResidentClaudeMonitor(t *testing.T) {
	f, machine, in := newInstalling(t, "true")
	const other = "sessionbbbbbbbbbbbbbbbbbba"
	const claudeInst = "cccccccccccccccc"
	const agent = "claude"
	const op3 = "ccccccccccccccccccccccccca"
	updates := []*apppb.UpdateAgent{
		{OperationId: op1, Agent: agent, ExpectedRevision: 1, Installation: claudeInst},
		{OperationId: op2, Agent: "codex", ExpectedRevision: 1, Installation: alphaInst},
		{OperationId: op3, Agent: "pi", ExpectedRevision: 1, Installation: "dddddddddddddddd"},
	}
	for _, up := range updates {
		if err := f.manage("agent.add", member, &apppb.AddAgent{Id: up.Agent, Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	install := func(name, id, version string) {
		machine.install(name, id, version)
		machine.mu.Lock()
		defer machine.mu.Unlock()
		inst := machine.programs[name][0].Installation
		inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, version, "/opt/"+name+"/lib/node_modules/alpha/cli.js"
	}
	for _, up := range updates {
		install(up.Agent, up.Installation, "1.0.0")
	}
	f.app.mgr.reconcile(f.ctx)
	old := f.app.gens.currentOf(agent).Agent.(*gate)
	for _, id := range []string{sid, other} {
		f.must("session.create", &apppb.CreateSession{Agent: agent, Id: id, Title: "t", Cwd: t.TempDir()})
	}
	var monitor atomic.Bool
	monitor.Store(true)
	f.app.mgr.tasks = func(_ context.Context, name string) (int, error) {
		if name == agent && monitor.Load() {
			return 1, nil
		}
		return 0, nil
	}
	in.before = func() {
		if monitor.Load() {
			t.Error("installer ran while the Monitor was active")
		}
		if gateForTest(f.app, agent) != nil {
			t.Error("lease gate remained held into installation")
		}
		for _, up := range updates {
			if f.operation(up.OperationId).GetPhase() != apppb.AgentPhase_AGENT_PHASE_WAITING {
				continue
			}
			if up.OperationId == op2 {
				if w := f.operation(op3).GetWait(); w.GetOperation() != op2 || w.GetAgent() != "codex" || w.GetBackgroundSessions() != 0 {
					t.Errorf("stale queue head: %v", w)
				}
			}
			install(up.Agent, up.Installation, "2.0.0")
			return
		}
	}
	for _, up := range updates {
		if err := f.manage("agent.update", member, up); err != nil {
			t.Fatal(err)
		}
	}
	waitForBlocker(t, f)
	if op := f.operation(op1); op.GetPhase() != apppb.AgentPhase_AGENT_PHASE_WAITING || op.GetWaitingFor() != 1 {
		t.Fatalf("missing Monitor wait count: %v", op)
	}
	for _, id := range []string{op2, op3} {
		queued := f.operation(id)
		wait := queued.GetWait()
		if queued.GetWaitingFor() != 0 || wait.GetOperation() != op1 || wait.GetAgent() != agent || wait.GetBackgroundSessions() != 1 || wait.GetActiveLeases() != 0 {
			t.Errorf("queued operation lacks blocker: %v", queued)
		}
	}
	f.app.Devices.(*fakeDevices).stand(strings.Repeat("0", 64), "member")
	token, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, networkScope(), time.Hour)
	code, body := f.api(loopback, token, "agent.operations", "{}")
	status, _ := json.Marshal(body)
	if code != 200 || !bytes.Contains(status, []byte(op2)) || !bytes.Contains(status, []byte("background")) || bytes.Contains(status, []byte("requester")) {
		t.Errorf("missing or unsafe queue status: %d %s", code, status)
	}
	limited, _ := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_READ, &apppb.TokenScope{Kind: &apppb.TokenScope_Session{Session: sid}}, time.Hour)
	if code, _ := f.api(loopback, limited, "agent.operations", "{}"); code != 403 {
		t.Errorf("session token: %d", code)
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
	for _, up := range updates {
		if ended := f.waitPhase(up.OperationId, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED); ended.Wait != nil {
			t.Errorf("stale blocker: %v", ended.Wait)
		}
	}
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
	if gate == nil {
		t.Fatal("missed the lease gate")
	}
	select {
	case <-gate:
		if time.Since(start) > limit {
			t.Fatal("gate released too late")
		}
	case <-time.After(time.Until(start.Add(limit))):
		t.Fatal("update held the gate longer than three seconds")
	}
	select {
	case <-old.started:
		old.release <- nil
		if time.Since(start) > limit {
			t.Fatal("dispatch resumed too late")
		}
	case <-time.After(time.Until(start.Add(limit))):
		t.Fatal("long lease starved dispatch")
	}
	f.waitIdle(sid)
	if err := f.manage("agent.cancelOperation", member, &apppb.CancelAgentOperation{Id: op1}); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_CANCELED)
}
