package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestUpdateAllowsTurnsDuringBackgroundWork(t *testing.T) {
	for _, tc := range []struct {
		name  string
		late  bool
		stale bool
	}{{"resident", false, false}, {"during drain", true, false}, {"last lease released before background refresh", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			f, machine, in := newInstalling(t, "true")
			var tasks atomic.Int32
			f.app.mgr.tasks = func(context.Context, string) int { return int(tasks.Load()) }
			machine.install("alpha", alphaInst, "1")
			machine.mu.Lock()
			inst := machine.programs["alpha"][0].Installation
			inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, "1.0.0", "/opt/lib/node_modules/alpha/cli.js"
			machine.mu.Unlock()
			f.app.mgr.reconcile(f.ctx)
			old := machine.gate(0)
			f.must("session.create", &apppb.CreateSession{Agent: "alpha", Id: sid, Title: "t", Cwd: t.TempDir()})
			var last *lease
			if tc.stale {
				f.app.mgr.tasks = f.app.taskedOf
			}
			if tc.late {
				l, err := f.app.gens.acquire(f.ctx, "alpha")
				if err != nil {
					t.Fatal(err)
				}
				defer l.release()
				last = l
			} else {
				tasks.Store(1)
			}
			if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
				t.Fatal(err)
			}
			for f.operation(op1).GetWaitingFor() != 1 {
				select {
				case <-f.ctx.Done():
					t.Fatal("update did not wait")
				case <-time.After(5 * time.Millisecond):
				}
			}
			if tc.stale {
				// The last turn published its transcript, but backgroundLoop
				// has not yet included its Monitor in the session snapshot.
				x, err := f.app.transcripts.index(f.ctx, sid)
				if err != nil || x == nil {
					t.Fatalf("missing transcript index: %v", err)
				}
				x.background.Store(&[]*apppb.BackgroundTask{{Task: "monitor"}})
				last.release()
			} else if tc.late {
				tasks.Store(1)
			}
			f.must("session.send", send("continue"))
			select {
			case got := <-old.started:
				if got != "continue" {
					t.Fatalf("unexpected input %q", got)
				}
				old.release <- nil
			case <-in.planned:
				t.Fatal("installer ran with background work")
			case <-time.After(4 * drainEvery):
				t.Fatal("background work blocked dispatch on the current program")
			}
			f.waitIdle(sid)
			if len(in.planned) != 0 || f.operation(op1).GetPhase() != apppb.AgentPhase_AGENT_PHASE_WAITING {
				t.Fatal("update did not remain waiting")
			}
			if err := f.manage("agent.cancelOperation", member, &apppb.CancelAgentOperation{Id: op1}); err != nil {
				t.Fatal(err)
			}
			f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_CANCELED)
		})
	}
}

func TestGateLiftBeforeWaitRegistration(t *testing.T) {
	a := &App{gens: newGenerations(), gated: map[string]map[string]struct{}{}, dirty: map[string]struct{}{}, wake: make(chan struct{}, 1)}
	_, release, err := a.holdAgent("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, gated := a.gens.tryAcquire("alpha"); !gated {
		t.Fatal("expected held agent")
	}
	// Force the lift between the failed lease and registration.
	release()
	a.waitGate("alpha", sid)
	select {
	case <-a.wake:
		if _, ok := a.dirty[sid]; !ok {
			t.Fatal("waiting session was not scheduled")
		}
	default:
		t.Fatal("missed the lift before registration")
	}
}
