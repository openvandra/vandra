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

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

type request struct {
	Network, Kind, Nonce string
	Offset               int
	Reservation          reservation
}

type reply struct {
	Leader uint64
	Ref    *consensus.SnapshotRef
	Plan   [32]byte
	Nonce  string
	Source Survivor
	Offset int
	Data   []byte
	End    bool
	Raft   uint64
	Failed bool
	// Scanning says the Node is up and its evidence is not ready. It is
	// neither evidence nor a vote.
	Scanning bool
}

func (n *Node) RecoveryQuery(ctx context.Context, from uint64, b []byte) ([]byte, error) {
	var q request
	if n.cfg.LoadLocal == nil || n.cfg.Peers == nil || from != n.cfg.Self && !slices.Contains(n.cfg.Peers(), from) {
		return nil, ErrEvidence
	}
	if from != n.cfg.Self {
		n.mu.Lock()
		n.seen[from] = n.cfg.Clock.Now()
		n.mu.Unlock()
	}
	if len(b) > consensus.MaxMessageSize || json.Unmarshal(b, &q) != nil || q.Network != n.cfg.Network || from == 0 || len(q.Nonce) != 16 {
		return nil, ErrEvidence
	}
	r, err := n.handleRecovery(ctx, from, q)
	if q.Kind == "probe" && ctx.Err() != nil {
		// The asker gave up on this attempt, which refuses it nothing.
		return nil, ctx.Err()
	}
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
	if q.Kind == "removed" {
		return n.removalStatus(ctx, from, q)
	}
	if q.Kind == "abort" {
		return n.abortSeal(ctx, from, q.Reservation)
	}
	if q.Kind == "attest" || q.Kind == "add" {
		return n.admit(from, q)
	}
	if q.Kind == "probe" {
		p, err := n.capture(ctx, from, q.Nonce, q.Reservation.Attempt)
		if errors.Is(err, ErrNotMember) {
			return reply{Source: Survivor{Node: n.cfg.Self, Nonmember: true}}, nil
		}
		if errors.Is(err, errScanning) {
			return reply{Scanning: true}, nil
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
	case "image", "held", "history", "audit":
		data := p.image
		if q.Kind == "audit" {
			data = p.audit
		}
		if q.Kind == "history" {
			data = p.history
		}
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
	if r.Aborted || len(r.Key) != ed25519.PublicKeySize || r.Epoch.Node != from || len(r.Attempt) != 16 || r.Epoch.N <= n.m.Epoch.N || r.Epoch.N == ^uint64(0) {
		return reply{}, ErrEvidence
	}
	if n.repair.reservations == nil {
		n.repair.reservations = map[uint64]reservation{}
	}
	old, exists := n.repair.reservations[from]
	if r.Serial == 0 || exists && (r.Serial < old.Serial || r.Serial == old.Serial && r.Attempt != old.Attempt) {
		return reply{}, ErrChanged
	}
	for id, other := range n.repair.reservations {
		if id != from && other.Epoch.N >= r.Epoch.N && (other.Plan != [32]byte{} || other.Expires > time.Now().UnixMilli()) {
			return reply{}, ErrChanged
		}
	}
	sealed := old.Plan != [32]byte{}
	if exists && old.Attempt == r.Attempt {
		if old.Aborted || old.Epoch != r.Epoch || !bytes.Equal(old.Key, r.Key) || !sealed && old.Expires <= time.Now().UnixMilli() {
			return reply{}, ErrChanged
		}
		if q.Kind == "reserve" {
			return reply{Raft: old.Raft}, nil
		}
		if old.Raft != r.Raft || r.Plan == [32]byte{} || sealed && old.Plan != r.Plan {
			return reply{}, ErrChanged
		}
		r.Floor = old.Floor
		r.Expires = 0
	} else {
		// A seal not above this Node's epoch is consumed: nothing it allows
		// can be installed any more. A Node that joined that epoch still
		// holds it.
		if sealed && !old.Aborted && n.m.Epoch.Less(old.Epoch) || q.Kind != "reserve" || r.Plan != [32]byte{} || !exists && len(n.repair.reservations) >= maxPeers {
			return reply{}, consensus.ErrBusy
		}
		r.Floor = n.repair.probe.source.Floor
		if r.Epoch.N <= r.Floor {
			return reply{}, ErrChanged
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
	n.repair.version++
	n.repair.probe.cut.Version = n.repair.version
	return reply{Raft: r.Raft}, nil
}

func (n *Node) call(ctx context.Context, to uint64, q request) (reply, error) {
	q.Network = n.cfg.Network
	b, err := json.Marshal(q)
	if err != nil || len(b) > consensus.MaxMessageSize {
		return reply{}, ErrEvidence
	}
	if to == n.cfg.Self {
		answer, err := n.RecoveryQuery(ctx, to, b)
		if err != nil {
			return reply{}, err
		}
		return decodeReply(answer, q.Nonce)
	}
	delay := 250 * time.Millisecond
	if q.Kind == "removed" {
		// A status reply includes a live ReadIndex. Use the caller's
		// discovery budget before retrying a slow quorum read.
		delay = time.Second
	}
	scanning := false
	for {
		attempt, stop := context.WithTimeout(ctx, delay)
		answer, err := n.cfg.Exchange(attempt, to, b)
		expired := errors.Is(attempt.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded)
		stop()
		// An unreachable Node may come back within the window, and is
		// silent only once the window has passed.
		if q.Kind == "probe" && err != nil && !expired && !errors.Is(err, ErrUnreachable) {
			return reply{}, ErrEvidence
		}
		if errors.Is(err, ErrEvidence) || errors.Is(err, registrar.ErrFull) {
			return reply{}, err
		}
		waits := false
		if err == nil {
			r, err := decodeReply(answer, q.Nonce)
			if err != nil || q.Kind != "probe" || !r.Scanning {
				return r, err
			}
			scanning, waits = true, true
		}
		if ctx.Err() != nil {
			if scanning {
				// It is up, so it is not missing.
				return reply{}, ErrEvidence
			}
			if errors.Is(err, ErrUnreachable) {
				return reply{}, ctx.Err()
			}
			return reply{}, err
		}
		if !expired {
			select {
			case <-ctx.Done():
				if scanning {
					return reply{}, ErrEvidence
				}
				return reply{}, ctx.Err()
			case <-time.After(delay):
			}
		}
		// A scan can end at any time, so waiting for it does not back off
		// further.
		if !waits {
			delay = min(delay*2, 2*time.Second)
		}
	}
}

func decodeReply(b []byte, nonce string) (reply, error) {
	var r reply
	if len(b) > consensus.MaxMessageSize || json.Unmarshal(b, &r) != nil || r.Nonce != nonce || r.Failed {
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
