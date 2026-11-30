package app

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// prepares holds where the preparing of each file shown stands, by
	// its blob name.
	prepares = "prepares"
	// maxPreparing bounds the files hashed at once; maxPrepareWaiting
	// those queued behind them, past which a prepare is refused as busy.
	maxPreparing      = 2
	maxPrepareWaiting = 16
)

var (
	// maxPrepareRows bounds the rows of prepares, the oldest ended let go
	// of first.
	maxPrepareRows = 256
	// maxPrepareJoined bounds the rows of one file yet to be prepared:
	// the names it was shown as and is asked for under.
	maxPrepareJoined = 8
)

// prepareTell is how often a file being hashed tells how far it is.
var prepareTell = time.Second

// preparer runs the hashing of files shown by reference that clients
// asked for.
type preparer struct {
	mu sync.Mutex
	// running are the files being hashed, by reference id.
	running map[string]*prepareJob
	// waiting counts the rows queued, as last read, and those queued
	// since. Commands, run in a transaction, read it without mu, which is
	// held across transactions.
	waiting atomic.Int32
	poke    chan struct{}
	// hold, set by tests, is called as each file starts to be hashed.
	hold func(ctx context.Context)
}

// prepareJob is the hashing of one file, and the rows, of each blob name
// it was shown as and asked under, that tell how far it is: at most
// maxPrepareJoined.
type prepareJob struct {
	rows   []string
	size   uint64
	hashed uint64
}

func (p *preparer) wake() {
	select {
	case p.poke <- struct{}{}:
	default:
	}
}

func busyPreparing() error {
	return &state.Rejection{Code: "busy", Message: "the Node is preparing other files; try again"}
}

// prepareShown queues the hashing of the file shown as m's blob, unless
// it is hashed or queued already.
func (a *App) prepareShown(tx state.Tx, m *apppb.PrepareShown) error {
	session, at, ok := shownName(m.GetBlob())
	if !ok {
		return invalid("blob: a file shown")
	}
	f, err := shownIn(tx, session, at)
	if err != nil {
		return err
	}
	if f == nil {
		return &state.Rejection{Code: "not_found", Message: "no such file shown"}
	}
	id, ok := shownRef(f)
	if !ok {
		return invalid("the file is not shown by reference")
	}
	if _, ok, err := a.up().readRef(id); err != nil || !ok {
		if err != nil {
			return err
		}
		return &state.Rejection{Code: "not_found", Message: "the Node no longer refers to the file"}
	}
	b, err := openPrepares(tx)
	if err != nil {
		return err
	}
	if e := b.entry(m.GetBlob()); e != nil && activePhase(e.GetPhase()) {
		return nil
	}
	next := &apppb.ShownPrepare{Size: f.GetSize()}
	if a.up().prepared(id, f.GetSize()) {
		next.Phase, next.Hashed = apppb.PreparePhase_PREPARE_PHASE_READY, f.GetSize()
	} else {
		joined := b.count(func(e *apppb.PrepareEntry) bool { return e.GetRef() == id && activePhase(e.GetPhase()) })
		if joined >= maxPrepareJoined || a.prep.waiting.Load() >= maxPrepareWaiting {
			return busyPreparing()
		}
		a.prep.waiting.Add(1)
		next.Phase = apppb.PreparePhase_PREPARE_PHASE_QUEUED
		a.prep.wake()
	}
	if ok, err := b.put(m.GetBlob(), id, next); err != nil || !ok {
		if err != nil {
			return err
		}
		return busyPreparing()
	}
	return b.save()
}

// failPrepares ends the prepares the last Node left queued or hashing as
// failed, for a client to ask again.
func (a *App) failPrepares(ctx context.Context) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		b, err := openPrepares(tx)
		if err != nil {
			return err
		}
		for _, e := range b.idx.GetEntries() {
			if activePhase(e.GetPhase()) {
				if err := b.end(e, apppb.PreparePhase_PREPARE_PHASE_FAILED); err != nil {
					return err
				}
			}
		}
		return b.save()
	})
}

// end writes e's row ended in phase, as of its size.
func (b *prepareBook) end(e *apppb.PrepareEntry, phase apppb.PreparePhase) error {
	row, err := b.row(e.GetBlob())
	if err != nil {
		return err
	}
	_, err = b.put(e.GetBlob(), e.GetRef(), &apppb.ShownPrepare{Phase: phase, Size: row.GetSize()})
	return err
}

// prepareLoop starts the prepares queued as hashing ends, joining those
// of a file being hashed already, until ctx ends.
func (a *App) prepareLoop(ctx context.Context) {
	for {
		if err := a.schedulePrepares(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("prepares not scheduled", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.prep.poke:
		}
	}
}

func (a *App) schedulePrepares(ctx context.Context) error {
	// A command pokes from inside its transaction; transactions run one at
	// a time, so an empty one waits for it to commit, and what it queued
	// to be read below.
	if err := a.srv.Update(ctx, func(state.Tx) error { return nil }); err != nil {
		return err
	}
	p := &a.prep
	p.mu.Lock()
	defer p.mu.Unlock()
	type join struct {
		job  *prepareJob
		blob string
	}
	var started map[string]*prepareJob
	var joins []join
	waiting := int32(0)
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		started, joins, waiting = map[string]*prepareJob{}, nil, 0
		b, err := openPrepares(tx)
		if err != nil {
			return err
		}
		for _, e := range b.idx.GetEntries() {
			if e.GetPhase() != apppb.PreparePhase_PREPARE_PHASE_QUEUED {
				continue
			}
			row, err := b.row(e.GetBlob())
			if err != nil {
				return err
			}
			job := p.running[e.GetRef()]
			if job == nil {
				job = started[e.GetRef()]
			}
			if job == nil && len(p.running)+len(started) >= maxPreparing {
				waiting++
				continue
			}
			if job == nil {
				job = &prepareJob{size: row.GetSize()}
				started[e.GetRef()] = job
			}
			if _, err := b.put(e.GetBlob(), e.GetRef(), &apppb.ShownPrepare{Phase: apppb.PreparePhase_PREPARE_PHASE_HASHING, Hashed: job.hashed, Size: job.size}); err != nil {
				return err
			}
			joins = append(joins, join{job, e.GetBlob()})
		}
		return b.save()
	})
	p.waiting.Store(waiting)
	if err != nil {
		return err
	}
	for _, j := range joins {
		j.job.rows = append(j.job.rows, j.blob)
	}
	for id, job := range started {
		p.running[id] = job
		a.turns.Go(func() { a.runPrepare(ctx, id, job) })
	}
	return nil
}

// runPrepare hashes the file reference id names, telling job's rows how
// far it is at most once each prepareTell, then how it ended. A Node
// stopped meanwhile leaves them hashing, for the next to fail.
func (a *App) runPrepare(ctx context.Context, id string, job *prepareJob) {
	p := &a.prep
	if p.hold != nil {
		p.hold(ctx)
	}
	last := time.Now()
	err := a.up().prepareRef(ctx, id, func(n uint64) {
		if time.Since(last) < prepareTell {
			return
		}
		last = time.Now()
		p.mu.Lock()
		defer p.mu.Unlock()
		job.hashed = n
		_ = a.tellPrepare(ctx, job.rows, apppb.PreparePhase_PREPARE_PHASE_HASHING, n, job.size)
	})
	if ctx.Err() != nil {
		return
	}
	phase, hashed := apppb.PreparePhase_PREPARE_PHASE_READY, job.size
	switch {
	case rejectionCode(err) == "gone":
		phase, hashed = apppb.PreparePhase_PREPARE_PHASE_CHANGED, 0
	case err != nil:
		slog.Warn("file not prepared", "error", err)
		phase, hashed = apppb.PreparePhase_PREPARE_PHASE_FAILED, 0
	}
	p.mu.Lock()
	delete(p.running, id)
	if err := a.tellPrepare(ctx, job.rows, phase, hashed, job.size); err != nil {
		slog.Warn("prepare not told", "error", err)
	}
	p.mu.Unlock()
	p.wake()
}

// rejectionCode is the code of the rejection err is, if it is one.
func rejectionCode(err error) string {
	var r *state.Rejection
	if errors.As(err, &r) {
		return r.Code
	}
	return ""
}

// tellPrepare writes the rows of blobs, those yet to end, as phase says.
func (a *App) tellPrepare(ctx context.Context, blobs []string, phase apppb.PreparePhase, hashed, size uint64) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		b, err := openPrepares(tx)
		if err != nil {
			return err
		}
		for _, blob := range blobs {
			e := b.entry(blob)
			if e == nil || !activePhase(e.GetPhase()) {
				continue
			}
			if _, err := b.put(blob, e.GetRef(), &apppb.ShownPrepare{Phase: phase, Hashed: hashed, Size: size}); err != nil {
				return err
			}
		}
		return b.save()
	})
}
