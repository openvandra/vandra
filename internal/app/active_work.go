package app

import (
	"context"

	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// ActiveWork summarizes work currently running in the App without mutating
// state. Known is false whenever any activity source could not be confirmed.
type ActiveWork struct {
	Known           bool
	Turns           int
	Background      int
	AgentOperations int
	Terminals       int
	Updating        bool
	UnknownReasons  []string
}

// ActiveWork inspects turns, background tasks, agent operations, and open
// terminals without modifying persistent state.
func (a *App) ActiveWork(ctx context.Context) ActiveWork {
	work := ActiveWork{Known: true}

	a.mu.Lock()
	work.Turns = len(a.active)
	if a.stepping {
		work.Turns++
	}
	work.Updating = a.updateReserved
	a.mu.Unlock()

	work.Terminals = a.terminals.count()
	a.terminalViewers.Range(func(_, _ any) bool {
		work.Terminals++
		return true
	})

	if shown := a.tasked.Load(); shown == nil {
		work.Known = false
		work.UnknownReasons = append(work.UnknownReasons, "background task status is not yet loaded")
	} else {
		work.Background = len(*shown)
	}

	if a.mgr != nil {
		if a.srv == nil {
			work.Known = false
			work.UnknownReasons = append(work.UnknownReasons, "agent operation store is unavailable")
		} else {
			unmarshalFailed := false
			err := a.eachEntity(ctx, agentOperations, func(b []byte) {
				op := &apppb.AgentOperation{}
				if proto.Unmarshal(b, op) != nil {
					unmarshalFailed = true
					return
				}
				if !agentops.Final(op.GetPhase()) && !a.mgr.resultPending(op.GetId()) {
					work.AgentOperations++
				}
			})
			if err != nil || unmarshalFailed {
				work.Known = false
				work.UnknownReasons = append(work.UnknownReasons, "could not inspect agent operations")
			}
		}
	}

	return work
}
