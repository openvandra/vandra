package app

import (
	"context"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	memoryPolicy = "memory-policy"
	// Agent IDs are nonempty. This gate is shared across agents.
	memoryPressureGate = ""
)

func (a *App) setMemoryPolicy(tx state.Tx, m *apppb.MemoryPolicy) error {
	if m.GetHoldTurns() {
		return putMessage(tx, memoryPolicy, "machine", &apppb.MemoryPolicy{HoldTurns: true})
	}
	if err := tx.Delete(memoryPolicy, "machine"); err != nil {
		return err
	}
	a.lifted(memoryPressureGate)
	return nil
}

func criticalMemory(r *apppb.MachineResources) bool {
	return r.RapidSwapGrowthBytes != nil || memoryBelow(r, .05)
}

func memoryBelow(r *apppb.MachineResources, threshold float64) bool {
	if r.CgroupAvailableFraction != nil && *r.CgroupAvailableFraction < threshold {
		return true
	}
	return r.AvailableBytes != nil && r.GetTotalBytes() > 0 && float64(r.GetAvailableBytes()) < threshold*float64(r.GetTotalBytes())
}

func (a *App) publishResources(ctx context.Context, r *apppb.MachineResources) error {
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		return putMessage(tx, resourcesName, "machine", r)
	})
	if err == nil && !criticalMemory(r) {
		a.lifted(memoryPressureGate)
	}
	return err
}

// A missing sample must not strand a queued request on an unsupported host.
func shouldHoldTurns(tx state.Tx) (bool, error) {
	if _, enabled, err := tx.Get(memoryPolicy, "machine"); err != nil || !enabled {
		return false, err
	}
	b, ok, err := tx.Get(resourcesName, "machine")
	if err != nil || !ok {
		return false, err
	}
	var r apppb.MachineResources
	if err := proto.Unmarshal(b, &r); err != nil {
		return false, err
	}
	return criticalMemory(&r), nil
}

// Leave the starting entry in its durable queue. Cancellation and later
// submissions still use the same commands as any other pending start.
func (a *App) holdForMemory(q *sessionQueue) (bool, error) {
	hold, err := shouldHoldTurns(q.tx)
	if err != nil {
		return false, err
	}
	if !hold && q.index.WaitingForMemory {
		// A held turn freed its slot. Reclaim it before dispatch.
		if err := a.activeSlot(q.tx, q.session, false); err != nil {
			if nodeFull(err) {
				a.scheduleRetry(q.session, time.Now().Add(time.Second))
				return true, nil
			}
			return false, err
		}
	}
	if q.index.WaitingForMemory != hold {
		q.index.WaitingForMemory = hold
		if err := q.save(); err != nil {
			return false, err
		}
	}
	if hold {
		// Resource updates and this registration are serialized by state.
		// An agent-gate recheck would immediately wake this waiter.
		a.waitForAgent(memoryPressureGate, q.session)
	}
	return hold, nil
}
