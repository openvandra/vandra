// Package groupnet carries the consensus group's messages between Nodes:
// a bounded queue per peer, drained in batches by one sender per peer.
package groupnet

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

const (
	// MaxMessage is one kernel message: a plugin message and its kind.
	MaxMessage = consensus.MaxMessageSize + 1
	// MaxBatch bounds the messages sent to a peer at once.
	MaxBatch = MaxMessage + 64<<10
	// MaxCount bounds the messages of a batch.
	MaxCount = consensus.QueuePerPeer
	// retryAfter is how long a peer whose batch failed is left alone:
	// what was queued meanwhile waits, past the bound it is dropped, and
	// raft sends again.
	retryAfter = time.Second
)

// Deliver sends one batch to a peer and returns once it was taken.
type Deliver func(ctx context.Context, to uint64, batch [][]byte) error

// Sender queues messages per peer and never blocks the caller.
type Sender struct {
	ctx     context.Context
	deliver Deliver
	run     func(func())
	mu      sync.Mutex
	peers   map[uint64]*peer
}

type peer struct {
	queue   [][]byte
	sending bool
}

// NewSender sends through deliver; run starts a peer's sender, which
// ends once its queue is empty or ctx ends.
func NewSender(ctx context.Context, deliver Deliver, run func(func())) *Sender {
	return &Sender{ctx: ctx, deliver: deliver, run: run, peers: map[uint64]*peer{}}
}

// Send rejects oversized messages and drops messages past the peer's queue bound.
func (s *Sender) Send(to uint64, msg []byte) error {
	if len(msg) > MaxMessage {
		return errors.New("groupnet: consensus message exceeds the single-message limit")
	}
	if s.ctx.Err() != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.peers[to]
	if p == nil {
		p = &peer{}
		s.peers[to] = p
	}
	if len(p.queue) >= consensus.QueuePerPeer {
		return nil
	}
	p.queue = append(p.queue, msg)
	if !p.sending {
		p.sending = true
		s.run(func() { s.drain(to, p) })
	}
	return nil
}

// drain sends p's queue in batches until it is empty.
func (s *Sender) drain(to uint64, p *peer) {
	for {
		s.mu.Lock()
		batch := take(p)
		if len(batch) == 0 || s.ctx.Err() != nil {
			p.sending = false
			if len(p.queue) == 0 {
				delete(s.peers, to)
			}
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		if s.deliver(s.ctx, to, batch) != nil {
			select {
			case <-s.ctx.Done():
			case <-time.After(retryAfter):
			}
		}
	}
}

// take removes the longest prefix of p's queue that fits a batch.
func take(p *peer) [][]byte {
	n, size := 0, 0
	for n < len(p.queue) && n < MaxCount && (n == 0 || size+len(p.queue[n]) <= MaxBatch) {
		size += len(p.queue[n])
		n++
	}
	batch := p.queue[:n:n]
	p.queue = p.queue[n:]
	return batch
}

// Check validates a batch a peer sent.
func Check(batch [][]byte) bool {
	if len(batch) == 0 || len(batch) > MaxCount {
		return false
	}
	size := 0
	for _, m := range batch {
		if len(m) == 0 || len(m) > MaxMessage {
			return false
		}
		size += len(m)
	}
	return size <= MaxBatch
}
