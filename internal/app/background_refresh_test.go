package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// failedBackgroundStore fails the background scan of sessions once the Node
// has indexed them on starting.
type failedBackgroundStore struct {
	*state.MemStore
	fail *atomic.Bool
}

func (s failedBackgroundStore) ReadRows(ctx context.Context, name string, after uint64, limit, size int) (state.Page, error) {
	if name == sessions && s.fail.Load() {
		return state.Page{}, errors.New("initial scan failed")
	}
	return s.MemStore.ReadRows(ctx, name, after, limit, size)
}

func TestUpdateAfterBackgroundInitFailure(t *testing.T) {
	a := New()
	devices := newFakeDevices()
	devices.stand(member.Key.String(), "member")
	a.Devices = devices
	m := newManager(a, testCatalog, nil, nil, nil)
	a.manager, a.mgr = m, m
	store := failedBackgroundStore{memStore(), new(atomic.Bool)}
	srv := openState(a, store)
	store.fail.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	f := &fixture{t: t, ctx: ctx, srv: srv, app: a}
	for id, name := range map[string]string{op1: "codex", op2: "pi"} {
		if err := f.manage("agent.add", member, &apppb.AddAgent{Id: name, Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if err := f.manage("agent.install", member, &apppb.InstallAgent{OperationId: id, Agent: name, ExpectedRevision: 1, Method: apppb.InstallMethod_INSTALL_METHOD_NPM}); err != nil {
			t.Fatal(err)
		}
	}
	go a.backgroundLoop(ctx)
	go m.runOperations(ctx)
	for _, id := range []string{op1, op2} {
		op := f.waitPhase(id, apppb.AgentPhase_AGENT_PHASE_FAILED)
		if op.GetError().GetCode() != "background_init_failed" || op.StartedMs != 0 {
			t.Fatalf("unexpected operation after scan failure: %v", op)
		}
	}
}

func TestUpdateUnresponsiveBackground(t *testing.T) {
	a := New()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	go func() {
		select {
		case <-a.backgroundCheck:
		case <-ctx.Done():
		}
	}()
	if err := a.refreshBackground(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("refresh lacked its own deadline: %v", err)
	}
}
