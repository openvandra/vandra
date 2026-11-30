package app

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// prepares holds where the preparing of each file shown stands, by
	// its blob name.
	prepares = "prepares"
	// maxPreparing bounds the files hashed at once; maxPrepareWaiting
	// those queued behind them, past which a prepare is refused as busy;
	// maxPrepareRows the rows kept, the oldest ended let go of first.
	maxPreparing      = 2
	maxPrepareWaiting = 16
)

var maxPrepareRows = 256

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
	// hold, set by tests, is called as each file starts to be hashed;
	// trimming, with the rows chosen to be let go of, before they are.
	hold     func(ctx context.Context)
	trimming func(blobs []string)
}

// prepareJob is the hashing of one file, and the rows, of each blob name
// it was shown as and asked under, that tell how far it is.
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
	row, err := loadPrepare(tx, m.GetBlob())
	if err != nil {
		return err
	}
	if p := row.GetPhase(); p == apppb.PreparePhase_PREPARE_PHASE_QUEUED || p == apppb.PreparePhase_PREPARE_PHASE_HASHING {
		return nil
	}
	next := &apppb.ShownPrepare{Size: f.GetSize(), UpdatedMs: time.Now().UnixMilli()}
	if a.up().prepared(id, f.GetSize()) {
		next.Phase, next.Hashed = apppb.PreparePhase_PREPARE_PHASE_READY, f.GetSize()
		return putMessage(tx, prepares, m.GetBlob(), next)
	}
	if a.prep.waiting.Load() >= maxPrepareWaiting {
		return &state.Rejection{Code: "busy", Message: "the Node is preparing other files; try again"}
	}
	a.prep.waiting.Add(1)
	next.Phase = apppb.PreparePhase_PREPARE_PHASE_QUEUED
	a.prep.wake()
	return putMessage(tx, prepares, m.GetBlob(), next)
}

func loadPrepare(tx state.Tx, blob string) (*apppb.ShownPrepare, error) {
	b, ok, err := tx.Get(prepares, blob)
	if err != nil || !ok {
		return nil, err
	}
	m := &apppb.ShownPrepare{}
	return m, proto.Unmarshal(b, m)
}

// preparesRows reads the rows of prepares, oldest first.
func (a *App) preparesRows(ctx context.Context) ([]state.Row, []*apppb.ShownPrepare, error) {
	var rows []state.Row
	var told []*apppb.ShownPrepare
	for after := uint64(0); ; {
		p, err := a.srv.Read(ctx, prepares, after, 256, 1<<20)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range p.Rows {
			after = r.Version
			m := &apppb.ShownPrepare{}
			if r.Deleted || proto.Unmarshal(r.Data, m) != nil {
				continue
			}
			rows = append(rows, r)
			told = append(told, m)
		}
		if !p.More {
			return rows, told, nil
		}
	}
}

// failPrepares ends the prepares the last Node left queued or hashing as
// failed, for a client to ask again.
func (a *App) failPrepares(ctx context.Context) error {
	rows, told, err := a.preparesRows(ctx)
	if err != nil {
		return err
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for i, m := range told {
			if p := m.GetPhase(); p == apppb.PreparePhase_PREPARE_PHASE_QUEUED || p == apppb.PreparePhase_PREPARE_PHASE_HASHING {
				m.Phase, m.UpdatedMs = apppb.PreparePhase_PREPARE_PHASE_FAILED, time.Now().UnixMilli()
				if err := putMessage(tx, prepares, rows[i].ID, m); err != nil {
					return err
				}
			}
		}
		return nil
	})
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
	rows, told, err := a.preparesRows(ctx)
	if err != nil {
		return err
	}
	if err := a.trimPrepares(ctx, rows, told); err != nil {
		return err
	}
	p := &a.prep
	p.mu.Lock()
	defer p.mu.Unlock()
	waiting := int32(0)
	defer func() { p.waiting.Store(waiting) }()
	for i, m := range told {
		if m.GetPhase() != apppb.PreparePhase_PREPARE_PHASE_QUEUED {
			continue
		}
		blob := rows[i].ID
		id := ""
		if session, at, ok := shownName(blob); ok {
			if f, ref, isRef, err := a.shownAt(ctx, session, at); err != nil {
				return err
			} else if f != nil && isRef {
				id = ref
			}
		}
		if id == "" {
			if err := a.tellPrepare(ctx, []string{blob}, apppb.PreparePhase_PREPARE_PHASE_CHANGED, 0, m.GetSize()); err != nil {
				return err
			}
			continue
		}
		job := p.running[id]
		if job == nil && len(p.running) >= maxPreparing {
			waiting++
			continue
		}
		if job == nil {
			job = &prepareJob{size: m.GetSize()}
			p.running[id] = job
			a.turns.Go(func() { a.runPrepare(ctx, id, job) })
		}
		job.rows = append(job.rows, blob)
		if err := a.tellPrepare(ctx, []string{blob}, apppb.PreparePhase_PREPARE_PHASE_HASHING, job.hashed, job.size); err != nil {
			return err
		}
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

func (a *App) tellPrepare(ctx context.Context, blobs []string, phase apppb.PreparePhase, hashed, size uint64) error {
	m := &apppb.ShownPrepare{Phase: phase, Hashed: hashed, Size: size, UpdatedMs: time.Now().UnixMilli()}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for _, b := range blobs {
			if err := putMessage(tx, prepares, b, m); err != nil {
				return err
			}
		}
		return nil
	})
}

// trimPrepares lets go of the oldest ended rows past maxPrepareRows: each
// only if, read again as it is let go of, it is still as it was chosen,
// not one asked for again since.
func (a *App) trimPrepares(ctx context.Context, rows []state.Row, told []*apppb.ShownPrepare) error {
	if len(rows) <= maxPrepareRows {
		return nil
	}
	var ended []int
	for i, m := range told {
		if !active(m) {
			ended = append(ended, i)
		}
	}
	slices.SortFunc(ended, func(x, y int) int { return cmp.Compare(told[x].GetUpdatedMs(), told[y].GetUpdatedMs()) })
	ended = ended[:min(len(ended), len(rows)-maxPrepareRows)]
	if a.prep.trimming != nil {
		var blobs []string
		for _, i := range ended {
			blobs = append(blobs, rows[i].ID)
		}
		a.prep.trimming(blobs)
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for _, i := range ended {
			now, ok, err := tx.Get(prepares, rows[i].ID)
			if err != nil {
				return err
			}
			if !ok || !bytes.Equal(now, rows[i].Data) {
				continue
			}
			if err := tx.Delete(prepares, rows[i].ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// active says whether a prepare is yet to end.
func active(m *apppb.ShownPrepare) bool {
	p := m.GetPhase()
	return p == apppb.PreparePhase_PREPARE_PHASE_QUEUED || p == apppb.PreparePhase_PREPARE_PHASE_HASHING
}
