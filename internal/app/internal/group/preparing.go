package group

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

type preparation struct {
	Reservation  reservation
	Participants []uint64
	Aborting     bool
}

func (n *Node) nextSerial(ctx context.Context) (uint64, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s := n.repair.serial + 1
	if s == 0 || n.repair.preparing != nil {
		return 0, ErrChanged
	}
	b, err := json.Marshal(s)
	if err != nil {
		return 0, err
	}
	if err = n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return tx.Put(LocalCollection, "serial", b) }); err != nil {
		return 0, err
	}
	n.repair.serial = s
	return s, nil
}
func (n *Node) savePreparation(ctx context.Context, p *preparation) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	err = n.cfg.Store.Update(ctx, func(tx registrar.Tx) error {
		if p == nil {
			return tx.Delete(LocalCollection, "preparing")
		}
		return tx.Put(LocalCollection, "preparing", b)
	})
	if err == nil {
		n.repair.preparing = p
	}
	return err
}
func (n *Node) prepare(ctx context.Context, p RecoveryPlan) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.repair.preparing != nil || p.Serial != n.repair.serial {
		return ErrChanged
	}
	step := &preparation{Reservation: reservation{Attempt: p.Attempt, Serial: p.Serial, Plan: p.Digest(), Epoch: p.Epoch}}
	for _, m := range p.Members {
		step.Participants = append(step.Participants, m.ID)
	}
	return n.savePreparation(ctx, step)
}
func (n *Node) restorePreparation(ctx context.Context, rows map[string][]byte) error {
	if b := rows["serial"]; b != nil && json.Unmarshal(b, &n.repair.serial) != nil {
		return ErrEvidence
	}
	if b := rows["preparing"]; b != nil {
		var p preparation
		if json.Unmarshal(b, &p) != nil || p.Reservation.Epoch.Node != n.cfg.Self || p.Reservation.Serial != n.repair.serial || len(p.Participants) == 0 || len(p.Participants) > maxPeers {
			return ErrEvidence
		}
		p.Aborting = true
		return n.savePreparation(ctx, &p)
	}
	return nil
}

// A crash after an acknowledgement can repeat an abort. A closed serial
// remains closed even if the seal was delayed until after its abort.
func (n *Node) retryAbort() {
	p := n.repair.preparing
	if p == nil || !p.Aborting || n.repair.aborting || n.cfg.Exchange == nil {
		return
	}
	n.repair.aborting = true
	n.cfg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, err := n.call(ctx, p.Participants[0], request{Kind: "abort", Nonce: newIncarnation(), Reservation: p.Reservation})
		n.mu.Lock()
		defer n.mu.Unlock()
		n.repair.aborting = false
		if n.repair.preparing != p {
			return
		}
		next := *p
		next.Participants = slices.Clone(p.Participants)
		if err != nil {
			next.Participants = append(next.Participants[1:], next.Participants[0])
			n.repair.preparing = &next
			return
		}
		next.Participants = next.Participants[1:]
		var pending *preparation
		if len(next.Participants) > 0 {
			pending = &next
		}
		if err := n.savePreparation(context.Background(), pending); err != nil {
			n.fail(err)
		}
	})
}
func (n *Node) abortAttempt(p RecoveryPlan) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.failed != nil || n.repair.preparing == nil || n.repair.preparing.Reservation.Serial != p.Serial {
		return
	}
	next := *n.repair.preparing
	next.Aborting = true
	if err := n.savePreparation(context.Background(), &next); err != nil {
		n.fail(err)
	}
}
func (n *Node) abortSeal(ctx context.Context, from uint64, r reservation) (reply, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if r.Epoch.Node != from || r.Serial == 0 || n.failed != nil || n.m == nil {
		return reply{}, ErrEvidence
	}
	old, ok := n.repair.reservations[from]
	if !ok || old.Serial > r.Serial || n.m.Epoch.N >= r.Epoch.N {
		return reply{}, nil
	}
	if old.Serial != r.Serial || old.Attempt != r.Attempt || old.Epoch != r.Epoch || old.Plan != [32]byte{} && old.Plan != r.Plan {
		return reply{}, ErrChanged
	}
	if old.Aborted {
		return reply{}, nil
	}
	old.Aborted = true
	old.Plan = r.Plan
	old.Expires = 0
	b, err := json.Marshal(old)
	if err != nil {
		return reply{}, err
	}
	if err = n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return tx.Put(LocalCollection, fmt.Sprintf("reserve-%x", from), b) }); err != nil {
		return reply{}, err
	}
	n.repair.reservations[from] = old
	n.repair.version++
	return reply{}, nil
}
