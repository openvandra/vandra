package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// A turn refused for earlier work waits as the session's running turn,
// with what its queueRoom holds behind it, until its agent says the work
// may have ended. No prompt is submitted twice to the queue.
func (a *App) runRecovering(id string, t *turn) error {
	out := &output{a: a, id: id, t: t}
	if t.reattach {
		a.liveLogs.adopt(id, t)
		return t.agent.(Reattacher).Reattach(t.ctx, t.ref, out)
	}
	if t.woken {
		return t.agent.(Waker).FollowWoken(t.ctx, t.ref, out)
	}
	wake, done := a.earlierWake(id, t)
	defer done()
	var held time.Time
	retried := t.retry > 0
	for {
		if err := t.ctx.Err(); err != nil {
			return err
		}
		if err := a.checkTurnChoice(t.ctx, id, t); err != nil {
			return err
		}
		// Only what happens from this try on may let the next go on.
		select {
		case <-wake:
		default:
		}
		var err error
		switch {
		case t.record.GetCompaction() && t.record.GetCompactInstructions() != "":
			err = t.agent.(InstructedCompactor).CompactWithInstructions(t.ctx, t.ref, out, t.record.GetCompactInstructions())
		case t.record.GetCompaction():
			err = t.agent.(Compactor).Compact(t.ctx, t.ref, out)
		default:
			err = t.agent.Turn(t.ctx, t.ref, t.prompt, out)
		}
		if err == nil || t.ctx.Err() != nil {
			return err
		}
		if errors.Is(err, ErrEarlierWork) {
			if held.IsZero() {
				held = time.Now()
				a.mu.Lock()
				t.earlierHeld = true
				a.mu.Unlock()
			}
			if err := a.awaitEarlierWork(id, t, out, wake, held); err != nil {
				return err
			}
			// Waiting for an earlier process is expected silence, not a stall.
			out.Alive()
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

func (a *App) checkTurnChoice(ctx context.Context, id string, t *turn) error {
	var node string
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		a.mu.Lock()
		t.ref.Native = s.GetNative()
		offered, known := a.models[s.GetAgent()]
		list := slices.Clone(offered)
		a.mu.Unlock()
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
			if ids := modelsFor(p, d); len(ids) > 0 {
				known = true
				list = nil
				for _, id := range ids {
					list = append(list, &apppb.Model{Id: id})
				}
			}
		}
		if t.ref.Model != "" && !t.customModel && known && !slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() == t.ref.Model }) {
			return errModelUnavailable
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
