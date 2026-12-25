package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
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
			f.app.mgr.tasks = func(context.Context, string) (int, error) { return int(tasks.Load()), nil }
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

// The account may say what it permits between a session finding it has
// not and registering to wait: that session is still looked at again,
// and one registered while it has not said is left waiting.
func TestAccountReportBeforeWaitRegistration(t *testing.T) {
	a := &App{gens: newGenerations(), gated: map[string]map[string]struct{}{}, dirty: map[string]struct{}{}, wake: make(chan struct{}, 1)}
	gen, _ := a.gens.register(Offered{ID: "alpha", Agent: accountGate{gate: newGate(t)}}, "")
	if !a.gens.unreported(gen) {
		t.Fatal("expected an account not yet reported")
	}
	a.waitAccount(gen, sid)
	select {
	case <-a.wake:
		t.Fatal("scheduled before the account said what it permits")
	default:
	}
	a.gens.report(gen)
	a.lifted("alpha")
	<-a.wake
	delete(a.dirty, sid)
	// Reported between the check and registration: no lift comes after.
	a.waitAccount(gen, sid)
	select {
	case <-a.wake:
		if _, ok := a.dirty[sid]; !ok {
			t.Fatal("waiting session was not scheduled")
		}
	default:
		t.Fatal("missed the account's report before registration")
	}
}

// A refresh can outlast the entire lease gate budget. Work begun and
// finished during it still invalidates the refresh.
func TestUpdateSlowBackgroundRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	a := New()
	openState(a, memStore())
	gen, _ := a.gens.register(Offered{ID: "alpha"}, "")
	gen.owned = true
	m := &manager{a: a, logs: newOperationLogs(func(string) {}), tasks: func(context.Context, string) (int, error) { return 0, nil }}
	done := make(chan error, 1)
	go func() {
		_, err := m.drain(ctx, &apppb.AgentOperation{Id: op1, Agent: "alpha"}, []string{"alpha"}, func(g *generation) bool { return g == gen })
		done <- err
	}()
	refresh := func() chan error {
		t.Helper()
		select {
		case reply := <-a.backgroundCheck:
			return reply
		case err := <-done:
			t.Fatalf("replaced before fresh task snapshot: %v", err)
		case <-ctx.Done():
			t.Fatal("no background refresh")
		}
		return nil
	}
	first := refresh()
	l, gated := a.gens.tryAcquire("alpha")
	if gated || l == nil {
		t.Fatal("refresh blocked a new turn")
	}
	l.startTurn()
	l.release()
	first <- nil
	second := refresh()
	// Terminal title polls keep taking short leases throughout a slow
	// refresh. Completed reads must not force another refresh.
	for range 3 {
		poll, gated := a.gens.tryAcquire("alpha")
		if gated || poll == nil {
			t.Fatal("refresh blocked title polling")
		}
		poll.release()
		time.Sleep(maxLeaseDrain/3 + 50*time.Millisecond)
	}
	if a.gens.gateOf("alpha") != nil {
		t.Fatal("slow refresh held the gate")
	}
	second <- nil
	select {
	case err := <-done:
		if err != nil || a.gens.currentOf("alpha") != nil {
			t.Fatalf("failed to withdraw after slow refresh: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("slow refresh prevented the update")
	}
}
