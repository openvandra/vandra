package app

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// Waiting uses the session's existing bounded queue: one pending turn and
// what its queueRoom holds behind it. No prompt is submitted twice to the queue.
func (a *App) runRecovering(id string, t *turn) error {
	out := &output{a: a, id: id, t: t}
	if t.reattach {
		// Losing the Node also loses any proof the turn never ran.
		out.Submitted()
		a.admitAttempt(id, t, false)
		a.liveLogs.adopt(id, t)
		return t.agent.(Reattacher).Reattach(t.ctx, t.ref, out)
	}
	if t.woken {
		a.admitAttempt(id, t, false)
		return t.agent.(Waker).FollowWoken(t.ctx, t.ref, out)
	}
	wait, poll := a.workWait, a.workPoll
	if wait == 0 {
		wait = 2 * time.Minute
	}
	if poll == 0 {
		poll = time.Second
	}
	var until time.Time
	var retryCause error
	retried := t.retry > 0
	for {
		if err := t.ctx.Err(); err != nil {
			return err
		}
		if retryCause != nil && t.pool != nil && !a.poolQuiet(id, t) {
			return retryCause
		}
		err := a.checkTurnChoice(t.ctx, id, t)
		if err != nil && (t.pool == nil || !RejectedBeforeExecution(err)) {
			return err
		}
		if t.pool != nil && len(t.pool.tried) > 1 && !time.Now().Before(t.pool.until) {
			return errors.New("pool retry deadline reached")
		}
		if err == nil && !a.admitAttempt(id, t, retryCause != nil) {
			return retryCause
		}
		switch {
		case err != nil:
			// The plan changed between queue admission and dispatch.
		case t.record.GetCompaction() && t.record.GetCompactInstructions() != "":
			err = t.agent.(InstructedCompactor).CompactWithInstructions(t.ctx, t.ref, out, t.record.GetCompactInstructions())
		case t.record.GetCompaction():
			err = t.agent.(Compactor).Compact(t.ctx, t.ref, out)
		default:
			err = t.agent.Turn(t.ctx, t.ref, t.prompt, out)
			rejected := errors.Is(err, ErrModelUnavailable)
			if (err == nil || rejected) && t.lease != nil && t.pool == nil && t.lease.sessionModels != nil {
				if p := t.ref.Provider; p == nil {
					a.refreshSessionCatalog(t.lease.generation, rejected)
				} else if isLocalAgentAccount(p.Kind) && (rejected || !hasNamedModels(t.accountModels)) {
					a.refreshAccountCatalog(t.lease.generation, p.ID, t.homeVersion, t.accountModels)
				}
			}
		}
		if err == nil || t.ctx.Err() != nil {
			return err
		}
		retryCause = err
		if t.pool != nil && (RejectedBeforeExecution(err) || errors.Is(err, ErrEarlierWork)) && !a.poolQuiet(id, t) {
			return err
		}
		if errors.Is(err, ErrEarlierWork) {
			if t.pool != nil && t.submitted.Load() {
				return err
			}
			if until.IsZero() {
				until = time.Now().Add(wait)
			}
			if !time.Now().Before(until) {
				return err
			}
			// Waiting for an earlier process is expected silence, not a stall.
			out.Alive()
			timer := time.NewTimer(min(poll, time.Until(until)))
			select {
			case <-t.ctx.Done():
				timer.Stop()
				return t.ctx.Err()
			case <-timer.C:
			}
			continue
		}
		if t.pool != nil {
			if !RejectedBeforeExecution(err) || t.submitted.Load() || t.record.GetCompaction() || !time.Now().Before(t.pool.until) {
				return err
			}
			apply, next := a.nextMember(id, t)
			if next != nil {
				return errors.Join(err, next)
			}
			t.notePoolAttempt("rejected_before_execution")
			apply()
			continue
		}
		if !t.submitted.Load() && !retried && errors.Is(err, ErrTransient) {
			retried = true
			t.recoveredTransient = true
			continue
		}
		return err
	}
}

// Check again after waiting: a receipt can land before its live callback.
func (a *App) poolQuiet(id string, t *turn) bool {
	if t.submitted.Load() {
		return false
	}
	err := a.publish(t.ctx, id, t)
	epoch, head := a.transcripts.head(id)
	if err != nil || head != t.record.GetStart() || !bytes.Equal(epoch, t.record.GetEpoch()) {
		t.submitted.Store(true)
	}
	return !t.submitted.Load()
}

// Order a retry against takeSteering without holding a lock across agent I/O.
func (a *App) admitAttempt(id string, t *turn, retry bool) bool {
	a.mu.Lock()
	if retry && t.submitted.Load() {
		a.mu.Unlock()
		return false
	}
	pending := t.steeringPending
	t.steeringClosed, t.steeringPending = false, false
	a.mu.Unlock()
	// A spurious touch could restart a failed agent-initiated turn.
	if pending {
		a.touch(id)
	}
	return true
}

func (a *App) checkTurnChoice(ctx context.Context, id string, t *turn) error {
	var node string
	_, learns := as[SessionModelSource](t.agent)
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		if t.pool != nil {
			if err := t.checkPoolPolicy(tx, s); err != nil {
				return err
			}
			if err := a.mayRun(tx, s, t.use); err != nil {
				return err
			}
			member := providerID(t.ref.Provider)
			if member == "" {
				member = "own"
			}
			if !t.pool.tried[member] {
				return errProviderUnavailable
			}
			policy := t.pool.pool
			policy.Members = []string{member}
			routes, err := a.poolMembers(tx, policy)
			if err != nil {
				return err
			}
			if member != "own" && (routes[0].destination != t.pool.binding.Destination || poolDestination(t.ref.Provider) != t.pool.binding.Destination) {
				return errProviderUnavailable
			}
			switch routes[0].Status {
			case "limited":
				return ErrBeforeLimited
			case "revoked":
				return ErrBeforeRevoked
			case "unknown":
			default:
				return errProviderUnavailable
			}
		}
		a.mu.Lock()
		t.ref.Native = s.GetNative()
		offered, known := a.models[s.GetAgent()]
		list := slices.Clone(offered)
		a.mu.Unlock()
		if learns && t.ref.Provider == nil && t.pool == nil {
			// A lazy agent may learn its models only by opening this
			// session. Give it the exact saved choice to apply or reject.
			known = hasNamedModels(list)
		}
		if t.ref.Provider != nil {
			p, err := loadProvider(tx, t.ref.Provider.ID)
			if isNotFound(err) {
				return errProviderUnavailable
			}
			if err != nil {
				return err
			}
			if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
				// Exit dispatch uses its grant, outside the owner roster; routing checks
				// the selected host and can choose a fallback before dialing it.
				if p.ExitId != "" {
					return nil
				}
				node = p.GetNode()
				return nil
			}
			d, ok := a.dialectFor(s.GetAgent(), p)
			if !ok {
				return errProviderUnavailable
			}
			if isLocalAgentAccount(p.GetKind()) {
				if p.GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
					return errProviderUnavailable
				}
				list = p.GetAccountModels()
				t.accountModels = list
				known = len(list) > 0 && (!learns || hasNamedModels(list))
			} else if ids := modelsFor(p, d); len(ids) > 0 {
				known = true
				list = nil
				for _, id := range ids {
					list = append(list, &apppb.Model{Id: id})
				}
			}
		}
		if t.ref.Model != "" && !t.customModel && known && !slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() == t.ref.Model }) {
			return ErrModelUnavailable
		}
		return nil
	})
	if err != nil || node == "" {
		return err
	}
	if a.Nodes == nil {
		return errBridgeUnavailable
	}
	_, self := a.Nodes.Self()
	if node == self.String() {
		return nil
	}
	remote, ok := parseNodeID(node)
	if !ok {
		return errBridgeUnavailable
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := a.Nodes.Client(check, remote); err != nil {
		return errBridgeUnavailable
	}
	return nil
}
