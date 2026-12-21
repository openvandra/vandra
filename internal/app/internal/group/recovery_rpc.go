package group

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

type request struct {
	Network, Kind, Nonce string
	Offset               int
	Reservation          reservation
}

type reply struct {
	Nonce  string
	Source Survivor
	Offset int
	Data   []byte
	End    bool
	Raft   uint64
	Failed bool
}

func (n *Node) RecoveryQuery(ctx context.Context, from uint64, b []byte) ([]byte, error) {
	var q request
	if n.cfg.LoadLocal == nil || len(b) > consensus.MaxMessageSize || json.Unmarshal(b, &q) != nil || q.Network != n.cfg.Network || from == 0 || len(q.Nonce) != 16 {
		return nil, ErrEvidence
	}
	r, err := n.handleRecovery(ctx, from, q)
	if err != nil {
		r = reply{Failed: true}
	}
	r.Nonce = q.Nonce
	out, err := json.Marshal(r)
	if len(out) > consensus.MaxMessageSize {
		return nil, registrar.ErrFull
	}
	return out, err
}

func (n *Node) handleRecovery(ctx context.Context, from uint64, q request) (reply, error) {
	if q.Kind == "probe" {
		p, err := n.capture(ctx, from, q.Nonce)
		if errors.Is(err, ErrNotMember) {
			return reply{Source: Survivor{Node: n.cfg.Self, Nonmember: true}}, nil
		}
		if err != nil {
			return reply{}, err
		}
		return reply{Source: p.source}, nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	p := n.repair.probe
	if p == nil || p.owner != from || p.nonce != q.Nonce || time.Now().After(p.expires) {
		return reply{}, ErrChanged
	}
	n.local.mu.Lock()
	defer n.local.mu.Unlock()
	if p.cut != n.cutLocked() {
		return reply{}, ErrChanged
	}
	switch q.Kind {
	case "image", "held":
		data := p.image
		if q.Kind == "held" {
			data = p.held
		}
		if q.Offset < 0 || q.Offset >= len(data) {
			return reply{}, ErrEvidence
		}
		end := min(len(data), q.Offset+pageSize)
		return reply{Offset: q.Offset, Data: data[q.Offset:end], End: end == len(data)}, nil
	case "reserve", "seal":
		return n.reserve(ctx, from, q)
	}
	return reply{}, ErrEvidence
}

func (n *Node) reserve(ctx context.Context, from uint64, q request) (reply, error) {
	r := q.Reservation
	if len(r.Key) != ed25519.PublicKeySize || r.Epoch.Node != from || len(r.Attempt) != 16 || r.Epoch.N <= n.m.Epoch.N || r.Epoch.N == ^uint64(0) {
		return reply{}, ErrEvidence
	}
	if n.repair.reservations == nil {
		n.repair.reservations = map[uint64]reservation{}
	}
	old, exists := n.repair.reservations[from]
	sealed := old.Plan != [32]byte{}
	if exists && old.Attempt == r.Attempt {
		if old.Epoch != r.Epoch || !bytes.Equal(old.Key, r.Key) || !sealed && old.Expires <= time.Now().UnixMilli() {
			return reply{}, ErrChanged
		}
		if q.Kind == "reserve" {
			return reply{Raft: old.Raft}, nil
		}
		if old.Raft != r.Raft || r.Plan == [32]byte{} || sealed && old.Plan != r.Plan {
			return reply{}, ErrChanged
		}
		r.Expires = 0
	} else {
		if sealed || q.Kind != "reserve" || r.Plan != [32]byte{} || !exists && len(n.repair.reservations) >= maxPeers {
			return reply{}, consensus.ErrBusy
		}
		id, err := consensus.NewRaftID()
		if err != nil {
			return reply{}, err
		}
		if slices.ContainsFunc(n.cons.Members(), func(m consensus.Member) bool { return m.Raft == id }) {
			return reply{}, ErrEvidence
		}
		for _, other := range n.repair.reservations {
			if other.Raft == id {
				return reply{}, ErrEvidence
			}
		}
		r.Raft = id
		r.Expires = time.Now().Add(5 * time.Minute).UnixMilli()
	}
	b, err := json.Marshal(r)
	if err != nil {
		return reply{}, err
	}
	if err := n.cfg.Store.Update(ctx, func(tx registrar.Tx) error { return tx.Put(LocalCollection, fmt.Sprintf("reserve-%x", from), b) }); err != nil {
		return reply{}, err
	}
	n.repair.reservations[from] = r
	return reply{Raft: r.Raft}, nil
}

func (n *Node) call(ctx context.Context, to uint64, q request) (reply, error) {
	q.Network = n.cfg.Network
	b, err := json.Marshal(q)
	if err != nil || len(b) > consensus.MaxMessageSize {
		return reply{}, ErrEvidence
	}
	var answer []byte
	if to == n.cfg.Self {
		answer, err = n.RecoveryQuery(ctx, to, b)
	} else {
		for delay := 250 * time.Millisecond; ; delay = min(delay*2, 2*time.Second) {
			answer, err = n.cfg.Exchange(ctx, to, b)
			if err == nil || ctx.Err() != nil {
				break
			}
			select {
			case <-ctx.Done():
				return reply{}, ctx.Err()
			case <-time.After(delay):
			}
		}
	}
	if err != nil {
		return reply{}, err
	}
	var r reply
	if len(answer) > consensus.MaxMessageSize || json.Unmarshal(answer, &r) != nil || r.Nonce != q.Nonce || r.Failed {
		return reply{}, ErrEvidence
	}
	return r, nil
}

func (n *Node) pages(ctx context.Context, to uint64, q request, want [32]byte, limit int) ([]byte, error) {
	var body bytes.Buffer
	for {
		q.Offset = body.Len()
		p, err := n.call(ctx, to, q)
		if err != nil {
			return nil, err
		}
		if p.Offset != q.Offset || len(p.Data) == 0 || len(p.Data) > pageSize || body.Len()+len(p.Data) > limit {
			return nil, ErrEvidence
		}
		body.Write(p.Data)
		if p.End {
			break
		}
	}
	if sha256.Sum256(body.Bytes()) != want {
		return nil, ErrEvidence
	}
	return body.Bytes(), nil
}
