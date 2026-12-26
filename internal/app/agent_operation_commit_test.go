package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentfind"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Reject the transaction after the operation and its event have been written.
type failedOperationStore struct {
	*state.MemStore
	phase      apppb.AgentPhase
	rejected   atomic.Int32
	persistent bool
	onRetry    func() error
}

func (s *failedOperationStore) Update(ctx context.Context, fn func(state.StoreTx) error) error {
	return s.MemStore.Update(ctx, func(tx state.StoreTx) error {
		if err := fn(tx); err != nil {
			return err
		}
		row, ok, err := tx.Get(agentOperations, op1)
		if err != nil || !ok {
			return err
		}
		var op apppb.AgentOperation
		if err := proto.Unmarshal(row.Data, &op); err != nil {
			return err
		}
		if op.GetPhase() == s.phase {
			if s.rejected.Add(1) == 1 || s.persistent {
				return context.DeadlineExceeded
			}
			if s.onRetry != nil {
				return s.onRetry()
			}
		}
		return nil
	})
}

func rejectedInstaller(t *testing.T, phase apppb.AgentPhase, persistent bool) (*fixture, *fakeMachine, *failedOperationStore, string) {
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLife)
	t.Cleanup(cancel)
	machine := &fakeMachine{t: t, programs: map[string][]agentfind.Observation{}}
	machine.install("alpha", alphaInst, "1")
	history := filepath.Join(t.TempDir(), "runs")
	in := &installer{script: fmt.Sprintf("echo run >> %q", history), planned: make(chan *apppb.AgentOperation, 8)}
	if phase == apppb.AgentPhase_AGENT_PHASE_FAILED {
		in.script += "; exit 1"
	} else {
		in.before = func() { machine.install("alpha", alphaInst, "2") }
	}
	a := New()
	devices := newFakeDevices()
	devices.stand(member.Key.String(), "member")
	a.Devices = devices
	m := newManager(a, testCatalog, machine.find, machine.launch, nil)
	m.automatic, m.plan = true, in.plan
	a.manager, a.mgr = m, m
	store := &failedOperationStore{MemStore: memStore(), phase: phase, persistent: persistent}
	srv := openState(a, store)
	f := &fixture{t: t, ctx: ctx, srv: srv, app: a, store: store.MemStore}
	f.start()
	f.eventually("agent discovery", func() bool { return f.offers("alpha") })
	return f, machine, store, history
}

func installForCommitTest(f *fixture, id string) {
	f.t.Helper()
	if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: id, Agent: "alpha", ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM}); err != nil {
		f.t.Fatal(err)
	}
}

func TestInstallerDoesNotRunAgainAfterARejectedPhaseCommit(t *testing.T) {
	for _, phase := range []apppb.AgentPhase{apppb.AgentPhase_AGENT_PHASE_VERIFYING, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED, apppb.AgentPhase_AGENT_PHASE_FAILED} {
		t.Run(phase.String(), func(t *testing.T) {
			f, _, store, history := rejectedInstaller(t, phase, false)
			installForCommitTest(f, op1)
			want := apppb.AgentPhase_AGENT_PHASE_SUCCEEDED
			if phase == apppb.AgentPhase_AGENT_PHASE_FAILED {
				want = phase
			}
			op := f.waitPhase(op1, want)
			runs, err := os.ReadFile(history)
			if store.rejected.Load() == 0 || err != nil || string(runs) != "run\n" || op.GetEndedMs() == 0 {
				t.Fatalf("unexpected installer history %q, %v: %v", runs, err, op)
			}
			if want == apppb.AgentPhase_AGENT_PHASE_FAILED && op.GetError().GetCode() != "exited" {
				t.Fatalf("lost installer failure: %v", op)
			}
		})
	}
}

func TestResultRetryStopsOnTerminalStoreError(t *testing.T) {
	for _, stop := range []error{state.ErrStopped, state.ErrIndeterminate} {
		t.Run(stop.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				node, cancel := context.WithCancel(t.Context())
				defer cancel()
				retried := make(chan struct{})
				store := &failedOperationStore{MemStore: memStore(), phase: apppb.AgentPhase_AGENT_PHASE_SUCCEEDED, onRetry: func() error {
					close(retried)
					return stop
				}}
				a := New()
				srv := openState(a, store)
				defer func() { _ = srv.Close() }()
				m := newManager(a, nil, nil, nil, nil)
				op := &apppb.AgentOperation{Id: op1, Agent: "alpha", Phase: apppb.AgentPhase_AGENT_PHASE_VERIFYING}
				if err := srv.Update(node, func(tx state.Tx) error { return saveOperation(tx, op) }); err != nil {
					t.Fatal(err)
				}
				m.finish(node, op, store.phase, "", "")
				<-retried
				// An indeterminate commit stops State itself. Check the retry
				// worker before a further attempt can hit the stopped State.
				synctest.Wait()
				if node.Err() != nil || m.resultPending(op1) || store.rejected.Load() != 2 {
					t.Fatalf("retry still active after %v: context %v, attempts %d", stop, node.Err(), store.rejected.Load())
				}
			})
		})
	}
}

func TestPersistentResultFailureReleasesAgentAndRunner(t *testing.T) {
	f, machine, store, _ := rejectedInstaller(t, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED, true)
	f.must("session.create", &apppb.CreateSession{Agent: "alpha", Id: sid, Title: "test", Cwd: t.TempDir()})
	old := machine.gate(0)
	f.must("session.send", send("first"))
	<-old.started
	installForCommitTest(f, op1)
	f.eventually("update waiting", func() bool { return f.operation(op1).GetWaitingFor() == 1 })
	f.must("session.send", send("queued"))
	old.release <- nil
	f.eventually("result retry", func() bool { return store.rejected.Load() >= 2 })
	next := machine.gate(1)
	select {
	case text := <-next.started:
		if text != "queued" {
			t.Fatal(text)
		}
	case <-f.ctx.Done():
		t.Fatal("agent still held after install")
	}
	next.release <- nil
	f.waitIdle(sid)
	installForCommitTest(f, op2)
	f.waitPhase(op2, apppb.AgentPhase_AGENT_PHASE_SUCCEEDED)
	release, err := f.app.ReserveUpdate(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	release()
	f.stop()
	if f.app.mgr.resultPending(op1) {
		t.Fatal("result retry outlived the Node")
	}
}

func TestCancelAfterRejectedInstallerStart(t *testing.T) {
	f, _, store, history := rejectedInstaller(t, apppb.AgentPhase_AGENT_PHASE_RUNNING, true)
	installForCommitTest(f, op1)
	f.eventually("start failure", func() bool { return store.rejected.Load() > 0 })
	if err := f.manage("agent.cancelOperation", member, &apppb.CancelAgentOperation{Id: op1}); err != nil {
		t.Fatal(err)
	}
	f.waitPhase(op1, apppb.AgentPhase_AGENT_PHASE_CANCELED)
	if _, err := os.Stat(history); !os.IsNotExist(err) {
		t.Fatal("installer ran after cancellation")
	}
}
