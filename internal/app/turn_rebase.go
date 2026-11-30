package app

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// rebaseTurns moves the records of session id's turns, and where its
// scan stands, from the epoch before its transcript's tail was found
// again to the one since, which h names, their offsets shift on: the
// items stand in the same order under it. A turn found in the transcript
// is named by where it starts, so it is named again. The scan goes on
// where it was; one under another epoch begins again.
func (a *App) rebaseTurns(ctx context.Context, id string, h transcriptHead, k *scanning) error {
	var moved []*apppb.Turn
	// gone are the ids moved records leave, by their place in moved.
	gone := map[int]string{}
	for after := uint64(0); ; {
		page, err := a.srv.Read(ctx, turnsOf(id), after, 256, 4<<20)
		if err != nil {
			return err
		}
		for _, e := range page.Rows {
			after = e.Version
			r := &apppb.Turn{}
			if e.Deleted || proto.Unmarshal(e.Data, r) != nil || !bytes.Equal(r.GetEpoch(), h.prev) {
				continue
			}
			r.Epoch, r.Start = h.epoch, r.GetStart()+h.shift
			if r.End != nil {
				*r.End += h.shift
			}
			if r.GetExternal() {
				gone[len(moved)] = r.GetId()
				r.Id = externalID(r.GetStart())
			}
			moved = append(moved, r)
		}
		if !page.More {
			break
		}
	}
	if bytes.Equal(k.state.GetEpoch(), h.prev) {
		k.state.Epoch, k.state.Scanned = h.epoch, k.state.GetScanned()+h.shift
		if owner := k.state.GetOwner(); strings.HasPrefix(owner, "x") {
			start, err := strconv.ParseUint(owner[1:], 16, 64)
			if err != nil {
				k.state.Owner = ""
			} else {
				k.state.Owner = externalID(start + h.shift)
			}
		}
		k.owner = nil
		for _, r := range moved {
			if r.GetId() == k.state.GetOwner() {
				k.owner = r
			}
		}
	}
	// A few at a time, each record with the id it leaves, the scan's state
	// with the last: a record moved already is under the new epoch, so a
	// pass cut short moves only those left the next time.
	for from := 0; ; from += scanBatch {
		to := min(from+scanBatch, len(moved))
		last := to == len(moved)
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			for i := from; i < to; i++ {
				if g, ok := gone[i]; ok {
					if err := tx.Delete(turnsOf(id), g); err != nil {
						return err
					}
				}
				if err := saveTurn(tx, id, moved[i]); err != nil {
					return err
				}
			}
			if last && bytes.Equal(k.state.GetEpoch(), h.epoch) {
				return saveScan(tx, id, k.state)
			}
			return nil
		}); err != nil || last {
			return err
		}
	}
}
