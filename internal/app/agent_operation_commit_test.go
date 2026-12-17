package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/agentfind"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Reject the transaction after the operation and its event have been written.
type failedOperationStore struct {
	*state.MemStore
	phase    apppb.AgentPhase
	rejected atomic.Bool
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
		if op.GetPhase() == s.phase && s.rejected.CompareAndSwap(false, true) {
			return context.DeadlineExceeded
		}
		return nil
	})
}

func TestInstallerDoesNotRunAgainAfterARejectedPhaseCommit(t *testing.T) {
	for _, phase := range []apppb.AgentPhase{
		apppb.AgentPhase_AGENT_PHASE_VERIFYING,
		apppb.AgentPhase_AGENT_PHASE_SUCCEEDED,
		apppb.AgentPhase_AGENT_PHASE_FAILED,
	} {
		t.Run(phase.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), fixtureLife)
			t.Cleanup(cancel)
			machine := &fakeMachine{t: t, programs: map[string][]agentfind.Observation{}}
			machine.install("alpha", alphaInst, "1")
			inst := machine.programs["alpha"][0].Installation
			inst.Method, inst.Writable, inst.Version, inst.Target = apppb.InstallMethod_INSTALL_METHOD_NPM, true, "1.0.0", "/opt/lib/node_modules/alpha/cli.js"
			in := &installer{script: "true", planned: make(chan *apppb.AgentOperation, 2)}
			want := apppb.AgentPhase_AGENT_PHASE_SUCCEEDED
			if phase == apppb.AgentPhase_AGENT_PHASE_FAILED {
				in.script = "exit 1"
				want = phase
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
			store := &failedOperationStore{MemStore: memStore(), phase: phase}
			srv := openState(a, store)
			f := &fixture{t: t, ctx: ctx, srv: srv, app: a, store: store.MemStore}
			f.start()
			f.eventually("agent discovery", func() bool { return f.offers("alpha") })
			if err := f.manage("agent.update", member, &apppb.UpdateAgent{OperationId: op1, Agent: "alpha", ExpectedRevision: 1, Installation: alphaInst}); err != nil {
				t.Fatal(err)
			}
			op := f.waitPhase(op1, want)
			if !store.rejected.Load() || len(in.planned) != 1 || op.GetEndedMs() == 0 {
				t.Fatalf("unexpected installer history: %v", op)
			}
			if want == apppb.AgentPhase_AGENT_PHASE_FAILED && op.GetError().GetCode() != "exited" {
				t.Fatalf("lost installer failure: %v", op)
			}
			release, err := a.ReserveUpdate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			release()
		})
	}
}
