package bridgeconv

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

type idleRun struct {
	Conversation
	// Advancing fake time does not synchronize the early check with Close.
	closed atomic.Bool
}

func (r *idleRun) Conv() *Conversation { return &r.Conversation }
func (r *idleRun) Close()              { r.closed.Store(true) }
func (r *idleRun) Alive() bool         { return !r.closed.Load() }

func TestIdleExitRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := &Runs[*idleRun]{Max: 3, Exit: true}
		var runs []*idleRun
		for _, group := range []string{"answer", "tool", "busy"} {
			r := &idleRun{}
			runs = append(runs, r)
			pool.runs = append(pool.runs, &held[*idleRun]{group: group, started: true, busy: true, run: r})
		}
		runs[1].Served(&apppb.BridgeTurn{}, []string{"call"}, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
		pool.Release(runs[0], true)
		pool.Release(runs[1], true)
		time.Sleep(15*time.Minute - time.Second)
		synctest.Wait()
		if !runs[0].Alive() || !runs[1].Alive() {
			t.Fatal("early eviction")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if runs[0].Alive() || runs[1].Alive() || !runs[2].Alive() {
			t.Fatal("wrong runs evicted")
		}
		pool.CloseAll()
	})
}
