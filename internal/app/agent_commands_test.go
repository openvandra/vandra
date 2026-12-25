package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type commandedGate struct {
	*gate
	commands func(context.Context) ([]*apppb.Command, error)
}

func (g commandedGate) Commands(ctx context.Context) ([]*apppb.Command, error) {
	return g.commands(ctx)
}

func TestAgentCommandsArePublishedAndBounded(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent {
		return commandedGate{gate: g, commands: func(context.Context) ([]*apppb.Command, error) {
			return commandList(), nil
		}}
	})
	for {
		a := &apppb.Agent{}
		if err := proto.Unmarshal(f.rows(agents)["gate"], a); err != nil {
			t.Fatal(err)
		}
		if len(a.GetCommands()) > 0 {
			checkCommandList(t, a.GetCommands())
			return
		}
		if f.ctx.Err() != nil {
			t.Fatal("commands never published")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAgentCommandsRetryAndRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int64
		list := []*apppb.Command{{Name: "tidy"}}
		g := commandedGate{gate: &gate{}, commands: func(ctx context.Context) ([]*apppb.Command, error) {
			call := calls.Add(1)
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != offerTimeout {
				t.Error("command discovery has no offer timeout")
			}
			if call <= 6 {
				return nil, errors.New("unavailable")
			}
			if call >= 9 {
				return []*apppb.Command{{Name: "count"}}, nil
			}
			return list, nil
		}}
		a, _, cancel := startCommandsLoop(t, g)
		defer func() { cancel(); a.turns.Wait() }()
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatalf("initial calls %d", calls.Load())
		}
		for i, minutes := range []int{1, 2, 4, 8, 10, 10} {
			time.Sleep(time.Duration(minutes)*time.Minute - time.Nanosecond)
			synctest.Wait()
			if calls.Load() != int64(i+1) {
				t.Fatalf("retried early: %d calls", calls.Load())
			}
			time.Sleep(time.Nanosecond)
			synctest.Wait()
			if calls.Load() != int64(i+2) {
				t.Fatalf("retry %d: %d calls", i+1, calls.Load())
			}
		}
		page := readAgentCommands(t, a, 0)
		published := &apppb.Agent{}
		if err := proto.Unmarshal(page.Rows[0].Data, published); err != nil {
			t.Fatal(err)
		}
		if len(published.GetCommands()) != 1 || !proto.Equal(published.GetCommands()[0], list[0]) {
			t.Fatalf("published commands %v", published.GetCommands())
		}
		time.Sleep(6 * time.Hour)
		synctest.Wait()
		if calls.Load() != 8 || len(readAgentCommands(t, a, page.Head).Rows) != 0 {
			t.Fatalf("unchanged refresh: %d calls", calls.Load())
		}
		time.Sleep(6 * time.Hour)
		synctest.Wait()
		changes := readAgentCommands(t, a, page.Head)
		if calls.Load() != 9 || len(changes.Rows) != 1 {
			t.Fatalf("changed refresh: %d calls, %v", calls.Load(), changes.Rows)
		}
		if err := proto.Unmarshal(changes.Rows[0].Data, published); err != nil {
			t.Fatal(err)
		}
		if published.GetCommands()[0].GetName() != "count" {
			t.Fatalf("refreshed commands %v", published.GetCommands())
		}
	})
}

func TestAgentCommandsTimeoutAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failures := make(chan error, 2)
		g := commandedGate{gate: &gate{}, commands: func(ctx context.Context) ([]*apppb.Command, error) {
			<-ctx.Done()
			failures <- ctx.Err()
			return nil, ctx.Err()
		}}
		a, _, cancel := startCommandsLoop(t, g)
		defer func() { cancel(); a.turns.Wait() }()
		synctest.Wait()
		time.Sleep(offerTimeout)
		synctest.Wait()
		if err := <-failures; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout error %v", err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		cancel()
		a.turns.Wait()
		if err := <-failures; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation error %v", err)
		}
	})
}

func startCommandsLoop(t *testing.T, g commandedGate) (*App, *state.MemStore, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	store := memStore()
	a := New(Offered{ID: "gate", Name: "Gate", Agent: g})
	srv := openState(a, store)
	// Its feeds' sweeper runs until it closes, inside a test's bubble too.
	t.Cleanup(func() { _ = srv.Close() })
	if err := a.publishAgents(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	a.startGeneration(ctx, a.gens.currentOf("gate"))
	return a, store, cancel
}

func readAgentCommands(t *testing.T, a *App, after uint64) state.Page {
	t.Helper()
	// agents is a live collection, so it is read through the State, which
	// holds live rows; the backing store keeps only persistent ones.
	page, err := a.srv.Read(context.Background(), agents, after, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return page
}
