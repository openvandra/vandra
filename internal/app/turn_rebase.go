package app

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// rebaseTurns moves the records of session id's turns, and where its
// scan stands, from the epoch before its transcript's tail was found
// again to the one since, which h names, their offsets shift on: the
// items stand in the same order under it. A turn found in the transcript
// is named by where it starts, so it is named again. The scan goes on
// where it was; one under another epoch begins again.
func (a *App) rebaseTurns(ctx context.Context, id string, h transcriptHead, k *scanning) error {
	var moved []string
	for after := uint64(0); ; {
		page, err := a.srv.Read(ctx, turnsOf(id), after, 256, 4<<20)
		if err != nil {
			return err
		}
		for _, e := range page.Rows {
			after = e.Version
			r := &apppb.Turn{}
			if !e.Deleted && proto.Unmarshal(e.Data, r) == nil && bytes.Equal(r.GetEpoch(), h.prev) {
				moved = append(moved, r.GetId())
			}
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
	}
	// A few at a time, each record with the id it leaves, the scan's state
	// with the last: a record moved already is under the new epoch, so a
	// pass cut short moves only those left the next time.
	for from := 0; ; from += scanBatch {
		to := min(from+scanBatch, len(moved))
		last := to == len(moved)
		if err := a.updateScan(ctx, id, h, func(tx state.Tx) error {
			for _, turn := range moved[from:to] {
				if err := h.move(tx, id, turn); err != nil {
					return err
				}
			}
			if last && bytes.Equal(k.state.GetEpoch(), h.epoch) {
				return k.resume(tx, id, h.epoch)
			}
			return nil
		}); err != nil || last {
			return err
		}
	}
}

// resume saves where the scan of session stands under epoch, with the
// record of the turn items go to as it is stored, if one found; one the
// Node ran is its own to change. A scan whose turn is gone begins again.
func (k *scanning) resume(tx state.Tx, session string, epoch []byte) error {
	k.owner = nil
	if strings.HasPrefix(k.state.GetOwner(), "x") {
		r, ok, err := loadTurn(tx, session, k.state.GetOwner())
		if err != nil {
			return err
		}
		if !ok || !bytes.Equal(r.GetEpoch(), epoch) {
			k.state = &apppb.TurnScan{}
			return nil
		}
		k.owner = r
	}
	return saveScan(tx, session, k.state)
}

// move places session's turn, under h's previous epoch, under its present
// one, naming it again if it was found. The record is read here, so that
// what it was given meanwhile, as an execution receipt, moves with it.
func (h transcriptHead) move(tx state.Tx, session, turn string) error {
	r, ok, err := loadTurn(tx, session, turn)
	if err != nil || !ok || !bytes.Equal(r.GetEpoch(), h.prev) {
		return err
	}
	r.Epoch, r.Start = h.epoch, r.GetStart()+h.shift
	if r.End != nil {
		*r.End += h.shift
	}
	if r.GetExternal() {
		if err := tx.Delete(turnsOf(session), turn); err != nil {
			return err
		}
		r.Id = externalID(r.GetStart())
	}
	return saveTurn(tx, session, r)
}
