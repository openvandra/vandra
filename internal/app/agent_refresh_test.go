package app

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// TestRefreshAsksAnAgentAgainAtOnce: a person's refresh has the agent asked
// again now, not after the hours an unchanged agent waits between looks.
func TestRefreshAsksAnAgentAgainAtOnce(t *testing.T) {
	var calls atomic.Int64
	f, machine := newManagedWith(t, func(_ *manager, m *fakeMachine) {
		m.wrap = func(g *gate) Agent {
			return commandedGate{gate: g, commands: func(context.Context) ([]*apppb.Command, error) {
				if calls.Add(1) == 1 {
					return []*apppb.Command{{Name: "tidy"}}, nil
				}
				return []*apppb.Command{{Name: "count"}}, nil
			}}
		}
	})
	machine.install("alpha", alphaInst, "1")
	f.app.mgr.reconcile(f.ctx)
	for calls.Load() == 0 {
		if f.ctx.Err() != nil {
			t.Fatal("the agent was never asked what it offers")
		}
		time.Sleep(time.Millisecond)
	}
	asked := calls.Load()
	if err := f.manage("agent.refresh", member, &apppb.RefreshAgents{Agent: "alpha"}); err != nil {
		t.Fatal(err)
	}
	for calls.Load() == asked {
		if f.ctx.Err() != nil {
			t.Fatal("a refresh left the agent unasked")
		}
		time.Sleep(time.Millisecond)
	}
}

type slowAccountGate struct {
	*gate
	calls     atomic.Int32
	active    atomic.Int32
	maxActive atomic.Int32
	started   chan int32
	finished  chan int32
	canceled  chan struct{}
	release   chan struct{}
}

func newSlowAccountGate(g *gate) *slowAccountGate {
	return &slowAccountGate{
		gate: g, started: make(chan int32, 8), finished: make(chan int32, 8),
		canceled: make(chan struct{}, 8), release: make(chan struct{}, 8),
	}
}

func (g *slowAccountGate) Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	n := g.calls.Add(1)
	active := g.active.Add(1)
	for max := g.maxActive.Load(); active > max && !g.maxActive.CompareAndSwap(max, active); max = g.maxActive.Load() {
	}
	g.started <- n
	defer func() {
		g.active.Add(-1)
		g.finished <- n
	}()
	select {
	case <-ctx.Done():
		g.canceled <- struct{}{}
		return nil, nil, ctx.Err()
	case <-g.release:
		return &apppb.AgentAccount{Label: fmt.Sprint("probe-", n)}, nil, nil
	}
}

func TestAccountRefreshSerializesSlowProbesAndCoalescesRequests(t *testing.T) {
	var slow *slowAccountGate
	f := newFixtureWith(t, func(g *gate) Agent {
		slow = newSlowAccountGate(g)
		return slow
	})
	first := <-slow.started
	for range 12 {
		f.app.queueAccountProbe("gate")
	}
	slow.release <- struct{}{}
	if got := <-slow.finished; got != first {
		t.Fatalf("finished probe %d, want %d", got, first)
	}
	second := <-slow.started
	if second == first {
		t.Fatalf("reused probe id %d", second)
	}
	slow.release <- struct{}{}
	if got := <-slow.finished; got != second {
		t.Fatalf("finished probe %d, want %d", got, second)
	}
	f.stop()
	if got := slow.calls.Load(); got != 2 {
		t.Fatalf("ran %d probes for repeated refreshes, want one follow-up", got)
	}
	if got := slow.maxActive.Load(); got != 1 {
		t.Fatalf("ran %d account probes at once", got)
	}
}

func TestAccountRefreshStopsBlockedProbeOnShutdown(t *testing.T) {
	var slow *slowAccountGate
	f := newFixtureWith(t, func(g *gate) Agent {
		slow = newSlowAccountGate(g)
		return slow
	})
	<-slow.started
	for range 12 {
		f.app.queueAccountProbe("gate")
	}
	f.stop()
	select {
	case <-slow.canceled:
	case <-time.After(time.Second):
		t.Fatal("probe did not observe shutdown")
	}
	if got := slow.calls.Load(); got != 1 {
		t.Fatalf("started %d probes after shutdown", got)
	}
}

func TestAccountRefreshCoalescesAgentsStillWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan string, 4)
		release := make(chan struct{})
		offer := func(id string) Offered {
			g := accountedGate{gate: &gate{}, account: func(ctx context.Context) (*apppb.AgentAccount, error) {
				started <- id
				select {
				case <-release:
					return &apppb.AgentAccount{Label: id}, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}
			return Offered{ID: id, Agent: g}
		}
		a := New(offer("alpha"), offer("beta"))
		srv := openState(a, memStore())
		defer func() { _ = srv.Close() }()
		if err := a.publishAgents(ctx); err != nil {
			t.Fatal(err)
		}
		a.turns.Go(func() { a.accountsLoop(ctx) })
		defer func() { cancel(); a.turns.Wait() }()
		first := <-started
		waiting := "alpha"
		if first == waiting {
			waiting = "beta"
		}
		for range 12 {
			a.queueAccountProbe(waiting)
		}
		close(release)
		synctest.Wait()
		if len(started) != 1 {
			t.Fatalf("started %d probes after the first, want one", len(started))
		}
		if got := <-started; got != waiting {
			t.Fatalf("probed %q, want %q", got, waiting)
		}
	})
}
