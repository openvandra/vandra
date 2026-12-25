package group

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// read is a linearizable read waiting for its index to be applied.
type read struct {
	key      string
	index    uint64
	got      bool
	done     chan struct{}
	entry    registrar.Entry
	err      error
	deadline time.Duration
	// term is the term the read was asked in: raft drops a read whose
	// leader lost its term, so it is answered then rather than at its
	// deadline.
	term uint64
	// epoch is the epoch it was asked in; an answer in another is none.
	epoch consensus.Epoch
}

func (n *Node) Lookup(ctx context.Context, principal, op string, at int64) (registrar.Operation, bool, error) {
	if _, err := n.GetLinear(ctx, ""); err != nil {
		return registrar.Operation{}, false, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.failed != nil || n.m == nil {
		return registrar.Operation{}, false, registrar.ErrUnavailable
	}
	return n.m.Lookup(principal, op, at)
}

func (n *Node) Evictions() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.m == nil {
		return 0
	}
	return n.m.Evictions()
}

func newIncarnation() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// readWait is how long a read waits for its index: a forwarded request
// lost on the way is never answered.
const readWait = 5 * time.Second

func (r *read) finish(e registrar.Entry, err error) {
	select {
	case <-r.done:
	default:
		r.entry, r.err = e, err
		close(r.done)
	}
}

// GetLinear reads key at a point a majority confirmed, never from a
// lease: a leader that slept cannot answer from a state others moved
// past. It waits until this Node has applied up to that point.
func (n *Node) GetLinear(ctx context.Context, key string) (registrar.Entry, error) {
	r, err := n.startRead(key)
	if err != nil {
		return registrar.Entry{}, err
	}
	select {
	case <-r.done:
		return r.entry, r.err
	case <-ctx.Done():
		return registrar.Entry{}, ctx.Err()
	}
}

func (n *Node) startRead(key string) (*read, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fenced() {
		return nil, registrar.ErrUnavailable
	}
	return n.startReadLocked(key)
}

func (n *Node) startReadLocked(key string) (*read, error) {
	if err := n.writable(); err != nil {
		return nil, err
	}
	if n.waiting() >= maxPending {
		return nil, fmt.Errorf("%w: too many reads waiting", registrar.ErrUnavailable)
	}
	n.readSeq++
	c := fmt.Sprintf("r/%s/%d", n.incarnation, n.readSeq)
	s := n.cons.Status()
	r := &read{key: key, done: make(chan struct{}), deadline: n.cfg.Clock.Now() + readWait, term: s.Term, epoch: s.Epoch}
	// Registered first: a single voter answers inside ReadIndex.
	n.reads[c] = r
	if err := n.cons.ReadIndex([]byte(c)); err != nil {
		delete(n.reads, c)
		return nil, unavailable(err)
	}
	n.serveReads()
	return r, nil
}

// readIndex is the plugin's answer to a read-index request.
func (n *Node) readIndex(ctx string, index uint64) {
	if n.stamped(ctx, index) {
		return
	}
	if r, ok := n.reads[ctx]; ok && r.epoch != n.cons.Status().Epoch {
		r.finish(registrar.Entry{}, ErrExpired)
		delete(n.reads, ctx)
	} else if ok {
		r.index, r.got = index, true
	}
	n.serveReads()
}

// serveReads answers every read whose index this Node has applied.
func (n *Node) serveReads() {
	if n.m == nil {
		return
	}
	for c, r := range n.reads {
		if r.got && n.m.Applied >= r.index {
			r.finish(n.m.Get(r.key), nil)
			delete(n.reads, c)
		}
	}
}
