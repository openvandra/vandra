package app

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentops"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (m *manager) resultPending(id string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recording[id]
}

func retryPhase(err error) bool {
	return !errors.Is(err, state.ErrStopped) && !errors.Is(err, state.ErrIndeterminate) && !errors.Is(err, errOperationEnded)
}

// An installer must never run unless its start was durably recorded.
func (m *manager) beginInstall(ctx context.Context, op *apppb.AgentOperation) error {
	for attempt := 0; ; attempt++ {
		err := m.writePhase(ctx, op, apppb.AgentPhase_AGENT_PHASE_RUNNING, "", "")
		if err == nil || !retryPhase(err) || attempt == 3 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond << attempt):
		}
	}
}

// Each outstanding result keeps its non-final row, so MaxPending bounds
// retries. A failed write no longer holds the runner or the agent gate.
func (m *manager) finish(ctx context.Context, op *apppb.AgentOperation, p apppb.AgentPhase, code, msg string) {
	save := func(write context.Context) error {
		if p == apppb.AgentPhase_AGENT_PHASE_SUCCEEDED && op.GetPhase() == apppb.AgentPhase_AGENT_PHASE_RUNNING {
			if err := m.writePhase(write, op, apppb.AgentPhase_AGENT_PHASE_VERIFYING, "", ""); err != nil {
				return err
			}
		}
		err := m.writePhase(write, op, p, code, msg)
		if err == nil && p == apppb.AgentPhase_AGENT_PHASE_SUCCEEDED {
			slog.Info("agent operation succeeded", "agent", op.GetAgent(), "action", op.GetAction().String())
		}
		return err
	}
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	err := save(write)
	cancel()
	if err == nil || !retryPhase(err) || ctx.Err() != nil {
		return
	}
	id := op.GetId()
	op = proto.CloneOf(op)
	slog.Warn("retrying agent operation result", "operation", id, "phase", p, "error", err)
	m.mu.Lock()
	m.recording[id] = true
	m.mu.Unlock()
	m.a.turns.Go(func() {
		defer func() { m.mu.Lock(); delete(m.recording, id); m.mu.Unlock() }()
		for delay := 250 * time.Millisecond; ; delay = min(2*delay, 5*time.Second) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			write, cancel := context.WithTimeout(ctx, endTimeout)
			err := save(write)
			cancel()
			if err == nil || !retryPhase(err) {
				return
			}
		}
	})
}

func (m *manager) writePhase(ctx context.Context, op *apppb.AgentOperation, p apppb.AgentPhase, code, msg string) error {
	var next *apppb.AgentOperation
	err := m.a.srv.Update(ctx, func(tx state.Tx) error {
		next = nil
		cur, err := loadOperation(tx, op.GetId())
		if err != nil || cur == nil {
			return err
		}
		if cur.GetPhase() == p {
			next = cur
			return nil
		}
		if !agentops.CanMove(cur.GetPhase(), p) {
			return nil
		}
		next = proto.Clone(op).(*apppb.AgentOperation)
		if agentops.Final(p) {
			endOperation(next, p, code, msg)
		} else {
			next.Phase = p
			next.Wait, next.WaitingFor = nil, 0
			if p == apppb.AgentPhase_AGENT_PHASE_RUNNING {
				next.StartedMs = time.Now().UnixMilli()
			}
		}
		if err := saveOperation(tx, next); err != nil {
			return err
		}
		if agentops.Final(p) {
			if err := m.a.agentOperationFinished(tx, next); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if next == nil {
		return errOperationEnded
	}
	proto.Reset(op)
	proto.Merge(op, next)
	return nil
}
