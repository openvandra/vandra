package group

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// ErrExpired answers a write or read whose outcome did not arrive in
// time: its proposal may have been lost with a leader. A write may be
// sent again under the same op.
var ErrExpired = fmt.Errorf("%w: no answer in time; retry under the same op", registrar.ErrUnavailable)

var _ registrar.Registrar = (*Node)(nil)

type opKey struct{ principal, op string }

// Pending is a write waiting for its entry to apply.
type Pending struct {
	key      opKey
	digest   string
	done     chan struct{}
	res      registrar.Result
	err      error
	deadline time.Duration
}

// Done is closed once the write is answered.
func (p *Pending) Done() <-chan struct{} { return p.done }

// Result is what applying the write produced, or why there is no answer.
func (p *Pending) Result() (registrar.Result, error) {
	if p.err != nil {
		return registrar.Result{}, p.err
	}
	return p.res, p.res.Err()
}

func (p *Pending) finish(res registrar.Result, err error) {
	select {
	case <-p.done:
	default:
		p.res, p.err = res, err
		close(p.done)
	}
}

// Submit proposes p and returns its waiter. Every waiter of an op is
// answered when an entry of that op applies, from the ledger: its result
// for the same command, op_conflict for another, even one whose own
// proposal was lost.
func (n *Node) Submit(p registrar.Proposal) (*Pending, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.writable(); err != nil {
		return nil, err
	}
	if n.fenced() {
		return nil, registrar.ErrUnavailable
	}
	w := &Pending{key: opKey{p.Principal, p.Op}, digest: p.Command.Digest(), done: make(chan struct{}), deadline: n.cfg.Clock.Now() + writeWait}
	if res, dig, ok := n.m.Op(p.Principal, p.Op, p.At); ok {
		w.finish(answer(res, dig, w.digest), nil)
		return w, nil
	}
	// The bound is the document's, on the entry itself; the log's covers
	// it as encoded.
	if len(p.Command.Key)+len(p.Command.Value) > registrar.MaxEntry {
		return nil, registrar.ErrFull
	}
	b := p.Encode()
	if len(b) > consensus.MaxEntrySize {
		return nil, registrar.ErrFull
	}
	if n.waiting() >= maxPending {
		return nil, fmt.Errorf("%w: too many writes waiting", registrar.ErrUnavailable)
	}
	// Registered first: a single voter applies inside Propose.
	n.pending[w.key] = append(n.pending[w.key], w)
	if _, err := n.cons.Propose(b); err != nil {
		n.dropWaiter(w)
		return nil, unavailable(err)
	}
	return w, nil
}

// writable refuses a write this Node cannot propose now.
func (n *Node) writable() error {
	if n.failed != nil {
		return fmt.Errorf("%w: %w", registrar.ErrUnavailable, ErrStopped)
	}
	if n.m == nil {
		return fmt.Errorf("%w: %w", registrar.ErrUnavailable, ErrNotMember)
	}
	return nil
}

func unavailable(err error) error {
	if errors.Is(err, consensus.ErrStopped) {
		err = consensus.ErrNoQuorum
	}
	return fmt.Errorf("%w: %w", registrar.ErrUnavailable, err)
}

func (n *Node) waiting() int {
	c := len(n.reads)
	for _, ws := range n.pending {
		c += len(ws)
	}
	return c
}

func (n *Node) dropWaiter(w *Pending) {
	ws := n.pending[w.key]
	for i, x := range ws {
		if x == w {
			ws = append(ws[:i], ws[i+1:]...)
			break
		}
	}
	if len(ws) == 0 {
		delete(n.pending, w.key)
	} else {
		n.pending[w.key] = ws
	}
}

// answer answers every waiter of a's op.
func (n *Node) answer(a applied) {
	for _, w := range n.pending[a.key] {
		w.finish(answer(a.res, a.dig, w.digest), nil)
	}
	delete(n.pending, a.key)
}

// answer is what a waiter for payload digest gets once the ledger holds
// its op with res for the command digest won.
func answer(res registrar.Result, won, digest string) registrar.Result {
	if won != digest {
		return registrar.Result{Code: registrar.CodeOpConflict}
	}
	return res
}

// Write submits p and waits for its answer.
func (n *Node) Write(ctx context.Context, p registrar.Proposal) (registrar.Result, error) {
	w, err := n.Submit(p)
	if err != nil {
		return registrar.Result{}, err
	}
	select {
	case <-w.done:
		return w.Result()
	case <-ctx.Done():
		return registrar.Result{}, ctx.Err()
	}
}

// Commit writes c under an op of its own, as this Node.
func (n *Node) Commit(ctx context.Context, c registrar.Command) (registrar.Revision, error) {
	var b [16]byte
	_, _ = rand.Read(b[:])
	res, err := n.Write(ctx, registrar.ForCaller(ctx, registrar.Proposal{Op: hex.EncodeToString(b[:]), Principal: n.principal(),
		At: time.Now().UnixMilli(), Command: c}))
	return res.Revision, err
}

func (n *Node) principal() string { return "node/" + strconv.FormatUint(n.cfg.Self, 16) }

// Get answers the entry as this Node applied it.
func (n *Node) Get(_ context.Context, key string) (registrar.Entry, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fenced() {
		return registrar.Entry{}, registrar.ErrUnavailable
	}
	if n.m == nil {
		return registrar.Entry{Key: key}, nil
	}
	return n.m.Get(key), nil
}

func (n *Node) List(_ context.Context, prefix string) ([]registrar.Entry, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.fenced() {
		return nil, registrar.ErrUnavailable
	}
	if n.m == nil {
		return nil, nil
	}
	return n.m.List(prefix), nil
}

// expire answers writes and reads past their deadline, so lost proposals
// never hold a slot.
func (n *Node) expire() {
	now := n.cfg.Clock.Now()
	for k, ws := range n.pending {
		ws = slices.DeleteFunc(ws, func(w *Pending) bool {
			if now > w.deadline {
				w.finish(registrar.Result{}, ErrExpired)
				return true
			}
			return false
		})
		if len(ws) == 0 {
			delete(n.pending, k)
		} else {
			n.pending[k] = ws
		}
	}
	term := n.cons.Status().Term
	for c, r := range n.reads {
		if now > r.deadline || (!r.got && r.term != term) {
			r.finish(registrar.Entry{}, ErrExpired)
			delete(n.reads, c)
		}
	}
}

func (n *Node) fenced() bool {
	return n.local.provisional || n.repair.fence != nil || n.retired() || n.failed != nil
}
