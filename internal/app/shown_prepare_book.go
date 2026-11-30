package app

import (
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// prepareIndex lists the rows of prepares, in its row "index".
	prepareIndex = "prepare-index"
	indexRow     = "index"
)

// prepareBook is prepares as one transaction sees it: every row is
// written through it, so its index is always the rows', and the rows are
// bounded where they are written.
type prepareBook struct {
	tx  state.Tx
	idx *apppb.PrepareIndex
	// changed says the index is to be written: a write unchanged would
	// still be a commit, which wakes the scheduler that follows it.
	changed bool
}

func openPrepares(tx state.Tx) (*prepareBook, error) {
	b := &prepareBook{tx: tx, idx: &apppb.PrepareIndex{}}
	data, ok, err := tx.Get(prepareIndex, indexRow)
	if err != nil || !ok {
		return b, err
	}
	return b, proto.Unmarshal(data, b.idx)
}

// entry is the index's entry of blob's row, nil if it has none.
func (b *prepareBook) entry(blob string) *apppb.PrepareEntry {
	i := slices.IndexFunc(b.idx.GetEntries(), func(e *apppb.PrepareEntry) bool { return e.GetBlob() == blob })
	if i < 0 {
		return nil
	}
	return b.idx.GetEntries()[i]
}

// count counts the entries keep says to.
func (b *prepareBook) count(keep func(*apppb.PrepareEntry) bool) int {
	n := 0
	for _, e := range b.idx.GetEntries() {
		if keep(e) {
			n++
		}
	}
	return n
}

// put writes blob's row, of the file reference ref names, as m says. A
// row new to prepares lets go of the oldest ended ones past
// maxPrepareRows; false if all are yet to end, and it is not written.
func (b *prepareBook) put(blob, ref string, m *apppb.ShownPrepare) (bool, error) {
	m.UpdatedMs = time.Now().UnixMilli()
	e := b.entry(blob)
	if e == nil {
		if ok, err := b.trim(maxPrepareRows - 1); !ok || err != nil {
			return false, err
		}
		e = &apppb.PrepareEntry{Blob: blob, Ref: ref}
		b.idx.Entries = append(b.idx.Entries, e)
	}
	e.Phase, e.UpdatedMs = m.GetPhase(), m.GetUpdatedMs()
	b.changed = true
	return true, putMessage(b.tx, prepares, blob, m)
}

// trim lets go of the oldest ended rows till at most most are left, and
// says whether they are.
func (b *prepareBook) trim(most int) (bool, error) {
	for len(b.idx.GetEntries()) > most {
		oldest := -1
		for i, e := range b.idx.GetEntries() {
			if !activePhase(e.GetPhase()) && (oldest < 0 || e.GetUpdatedMs() < b.idx.GetEntries()[oldest].GetUpdatedMs()) {
				oldest = i
			}
		}
		if oldest < 0 {
			return false, nil
		}
		if err := b.tx.Delete(prepares, b.idx.GetEntries()[oldest].GetBlob()); err != nil {
			return false, err
		}
		b.idx.Entries = slices.Delete(b.idx.Entries, oldest, oldest+1)
		b.changed = true
	}
	return true, nil
}

// save writes the index, if it changed.
func (b *prepareBook) save() error {
	if !b.changed {
		return nil
	}
	return putMessage(b.tx, prepareIndex, indexRow, b.idx)
}

// row reads blob's row.
func (b *prepareBook) row(blob string) (*apppb.ShownPrepare, error) {
	data, ok, err := b.tx.Get(prepares, blob)
	if err != nil || !ok {
		return nil, err
	}
	m := &apppb.ShownPrepare{}
	return m, proto.Unmarshal(data, m)
}

// activePhase says whether a prepare in phase p is yet to end.
func activePhase(p apppb.PreparePhase) bool {
	return p == apppb.PreparePhase_PREPARE_PHASE_QUEUED || p == apppb.PreparePhase_PREPARE_PHASE_HASHING
}
