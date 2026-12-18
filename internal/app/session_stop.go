package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxStops bounds the sessions whose processes are asked to stop or start
// and not yet done.
const maxStops = 16

// Stopping is an agent that keeps a process of each session's own between
// turns, which the user may stop and start.
type Stopping interface {
	// StopSession ends s's process, whatever it carries; it is called only
	// while no turn of s runs.
	StopSession(ctx context.Context, s SessionRef) error
	// StartSession starts s's process at rest, resuming s as its next turn
	// would; s is given as for a turn.
	StartSession(ctx context.Context, s SessionRef) error
}

// stopAsk is what a session's process is asked to do: start, or stop.
type stopAsk struct {
	start    bool
	idleOnly bool
}

func (a *App) stopProcess(ctx context.Context, c state.Call) error {
	var m apppb.StopSession
	if proto.Unmarshal(c.Payload, &m) != nil {
		return invalid("malformed payload")
	}
	tx := c.Tx
	s, err := a.stoppable(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	_, token := tokenFrom(ctx, c.Peer)
	ask := stopAsk{idleOnly: token && !m.GetForce()}
	if token {
		queued, pending, err := a.processWork(tx.Get, s.GetId())
		if err != nil {
			return err
		}
		switch {
		case pending:
			return &state.Rejection{Code: "pending", Message: "the session has unanswered requests"}
		case queued:
			return &state.Rejection{Code: "queued", Message: "the session has queued messages"}
		case s.GetRetry() != nil:
			return &state.Rejection{Code: "retry", Message: "the session has a pending retry"}
		case ask.idleOnly:
			if err := requireIdleProcess(a.agent(s.GetAgent()), s); err != nil {
				return err
			}
		}
	}
	if s.GetRetry() != nil {
		if err := a.dropRetry(tx, s); err != nil {
			return err
		}
		s.LastTurn = outcome(apppb.TurnStatus_TURN_STATUS_CANCELLED, "")
	}
	// A turn waiting for the earlier work the process carries goes on once
	// the process has stopped, with the session's settings.
	earlier := a.waitingEarlier(s.GetId())
	if s.GetState() == apppb.SessionState_SESSION_STATE_RUNNING && !earlier {
		if err := a.endTurn(tx, s, false); err != nil {
			return err
		}
	}
	if err := a.askStop(s.GetId(), ask); err != nil {
		return err
	}
	if earlier {
		a.earlierSettled(s.GetId())
	}
	return saveSession(tx, s)
}

// A Waker can be at work before step records its turn.
func requireIdleProcess(agent Agent, s *apppb.Session) error {
	if len(s.GetBackground()) > 0 || anyRunning(s.GetSubagents()) {
		return &state.Rejection{Code: "background", Message: "the session has background tasks or running subagents; force would end them"}
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || agentAwake(agent, s) {
		return &state.Rejection{Code: "running", Message: "a turn is in progress; set force to true to cancel it first"}
	}
	return nil
}

func (a *App) startProcess(tx state.Tx, m *apppb.StartSession) error {
	s, err := a.stoppable(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if s.GetNative() == "" {
		return invalid("the session has no conversation to resume yet")
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		return &state.Rejection{Code: "running", Message: "a turn runs the session's process"}
	}
	// Refused as its next turn would be; a provider standing in is chosen
	// for it as for that turn.
	if _, refused, err := a.turnProvider(tx, s); err != nil || refused != "" {
		if err != nil {
			return err
		}
		return &state.Rejection{Code: "unavailable", Message: refused}
	}
	if err := a.askStop(s.GetId(), stopAsk{start: true}); err != nil {
		return err
	}
	return saveSession(tx, s)
}

// stoppable loads session id, one whose agent keeps it a process to stop
// and start.
func (a *App) stoppable(tx state.Tx, id string) (*apppb.Session, error) {
	s, err := loadSession(tx, id)
	if err != nil {
		return nil, err
	}
	if _, ok := as[Stopping](a.agent(s.GetAgent())); !ok {
		return nil, &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " keeps no process of a session's own on this Node"}
	}
	return s, nil
}

// askStop records what session id's process is asked to do, the last ask
// replacing one not yet taken, for step to take once no turn runs.
func (a *App) askStop(id string, ask stopAsk) error {
	a.mu.Lock()
	_, asked := a.stopAsks[id]
	if !asked && len(a.stopAsks)+len(a.stopping) >= maxStops {
		a.mu.Unlock()
		return &state.Rejection{Code: "busy", Message: "too many processes are being stopped or started"}
	}
	a.stopAsks[id] = ask
	a.mu.Unlock()
	a.touch(id)
	return nil
}

// stopBusy says whether session id's process is being stopped or started
// now, while which no turn of it starts.
func (a *App) stopBusy(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, busy := a.stopping[id]
	return busy
}

// stopAsked says whether session id's process is asked to stop or start.
func (a *App) stopAsked(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, asked := a.stopAsks[id]
	return asked
}

// takeStop takes what session id's process is asked to do, as no turn of
// it runs.
func (a *App) takeStop(id string) (stopAsk, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ask, ok := a.stopAsks[id]
	if !ok {
		return stopAsk{}, false
	}
	delete(a.stopAsks, id)
	a.stopping[id] = struct{}{}
	return ask, true
}

// stopPending says whether session id's process is asked to stop.
func (a *App) stopPending(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	ask, asked := a.stopAsks[id]
	return asked && !ask.start
}

// A new turn starts the process itself and supersedes an idle-only stop.
// Only an unconditional stop may cancel the turn.
func (a *App) turnTakesProcess(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ask := a.stopAsks[id]; ask.start || ask.idleOnly {
		delete(a.stopAsks, id)
	}
}

// doStop does ask with session id's process, on the agent l leases, and lets
// the session go on.
func (a *App) doStop(ctx context.Context, id string, ask stopAsk, l *lease) {
	defer func() {
		l.release()
		a.mu.Lock()
		delete(a.stopping, id)
		a.mu.Unlock()
		a.touch(id)
		a.pokeProcesses()
	}()
	st, ok := as[Stopping](l.Agent)
	if !ok {
		return
	}
	var r SessionRef
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		r = ref(s)
		if ask.idleOnly {
			return requireIdleProcess(l.Agent, s)
		}
		if !ask.start {
			return nil
		}
		// As its next turn would run, a provider standing in for an own
		// configuration turned off chosen for it as for that turn.
		provider, refused, err := a.turnProvider(tx, s)
		if err != nil {
			return err
		}
		if refused != "" {
			return &state.Rejection{Code: "unavailable", Message: refused}
		}
		r = ref(s)
		runAt(l.Agent, &r)
		r.Provider, r.Tools = provider, a.offeredTools(false)
		return saveSession(tx, s)
	})
	if err == nil && ask.start {
		err = st.StartSession(ctx, r)
	} else if err == nil {
		err = st.StopSession(ctx, r)
	}
	if err == nil && !ask.start {
		err = a.srv.Update(ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, id)
			if err != nil {
				return err
			}
			if s.GetLastTurn().GetCode() != "earlier_work" {
				return nil
			}
			s.LastTurn = nil
			return saveSession(tx, s)
		})
	}
	if err != nil && ctx.Err() == nil {
		slog.Warn("session process", "session", id, "start", ask.start, "error", err)
		if ask.start {
			a.startFailed(ctx, id, err)
		}
	}
}

// startFailed records, as a failed turn is, why session id's process did
// not start, refused since it was asked or failing to: the session shows
// it.
func (a *App) startFailed(ctx context.Context, id string, why error) {
	msg := why.Error()
	var r *state.Rejection
	if errors.As(why, &r) {
		msg = r.Message
	}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		s.LastTurn = outcome(apppb.TurnStatus_TURN_STATUS_FAILED, msg)
		s.LastTurn.Code = failureCode(why)
		return saveSession(tx, s)
	})
	if err != nil && ctx.Err() == nil {
		slog.Warn("session process start not recorded", "session", id, "error", err)
	}
}
