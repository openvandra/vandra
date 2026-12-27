package app

import (
	"strconv"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const compactHistory = "compact-history"
const historyPageSize = 32

// Bound a single turn even for a faulty agent reporting a boundary on
// every line. Session history is paged independently.
const maxTurnBoundaries = 1024

func appendRecent(list []*apppb.CompactRecord, record *apppb.CompactRecord) []*apppb.CompactRecord {
	if len(list) == maxTurnBoundaries {
		list = list[1:]
	}
	return append(list, record)
}

func pageKey(id string, page uint32) string {
	if page == 0 {
		return id
	}
	return id + "-" + strconv.FormatUint(uint64(page), 10)
}

func recentCompactions(tx state.Tx, id string, page uint32) (*apppb.CompactStatus, error) {
	b, ok, err := tx.Get(compactHistory, pageKey(id, page))
	h := &apppb.CompactStatus{}
	if err != nil || !ok {
		return h, err
	}
	return h, proto.Unmarshal(b, h)
}

// Attribute a /compact boundary to its initiating turn. A safety-net
// boundary during ordinary work stands on its own, even if that turn fails.
func compactRecords(s *apppb.Session, r *apppb.Turn, c compactReading) {
	r.CompactRecords = nil
	for _, reading := range c.records {
		e := proto.CloneOf(reading)
		e.Turn = r.Id
		e.Threshold = r.CompactThreshold
		if e.AtMs == 0 {
			e.AtMs = r.EndedMs
		}
		r.CompactRecords = appendRecent(r.CompactRecords, e)
	}
	if r.Compaction {
		if len(r.CompactRecords) == 0 {
			r.CompactRecords = []*apppb.CompactRecord{{AtMs: r.EndedMs, Turn: r.Id, Threshold: r.CompactThreshold, BeforeTokens: r.BeforeTokens}}
		}
		e := r.CompactRecords[len(r.CompactRecords)-1]
		e.Source = sourceName(r.TriggerSource)
		e.Outcome = strings.ToLower(strings.TrimPrefix(r.Outcome.Status.String(), "TURN_STATUS_"))
		if e.BeforeTokens != nil {
			r.BeforeTokens = e.BeforeTokens
		} else {
			e.BeforeTokens = r.BeforeTokens
		}
	}
	if len(r.CompactRecords) > 0 {
		e := r.CompactRecords[len(r.CompactRecords)-1]
		failed := r.Compaction && r.Outcome.GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED
		s.CompactBlocked = e.GetThreshold() > 0 && (failed || e.AfterTokens == nil || e.GetAfterTokens() >= e.GetThreshold())
	}
}

func saveCompactHistory(tx state.Tx, s *apppb.Session, r *apppb.Turn) error {
	if len(r.CompactRecords) == 0 {
		return nil
	}
	h, err := recentCompactions(tx, s.Id, 0)
	if err != nil {
		return err
	}
	for _, e := range r.CompactRecords {
		if len(h.Recent) == historyPageSize {
			page := h.PreviousPage + 1
			if err := putMessage(tx, compactHistory, pageKey(s.Id, page), h); err != nil {
				return err
			}
			h = &apppb.CompactStatus{PreviousPage: page}
		}
		h.Recent = append(h.Recent, e)
	}
	return putMessage(tx, compactHistory, s.Id, h)
}
