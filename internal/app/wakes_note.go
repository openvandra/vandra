package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxNoted bounds the wakeups a note has, and maxNotedSchedule the cron
// expression of each.
const (
	maxNoted         = 32
	maxNotedSchedule = 64
)

var errNoteUnseen = errors.New("the session has no turn to say under that its wakeups were stopped")

// lastRecord is the record of session id's latest turn, which has ended.
func lastRecord(tx state.Tx, id string) (*apppb.Session, *apppb.Turn, error) {
	s, err := loadSession(tx, id)
	if err != nil {
		return nil, nil, err
	}
	r, ok, err := loadTurn(tx, id, turnID(s.GetTurns()))
	if err == nil && (!ok || r.GetOutcome() == nil) {
		err = errNoteUnseen
	}
	return s, r, err
}

// putNote has turn r of s say note: in the record, which keeps it once
// other turns follow, and in s while it is the latest. How the turn ended
// stays as it was.
func putNote(tx state.Tx, s *apppb.Session, r *apppb.Turn, note *apppb.TurnNote) error {
	r.Outcome.Note = note
	if err := saveTurn(tx, s.GetId(), r); err != nil {
		return err
	}
	if s.GetLastTurn() == nil || r.GetId() != turnID(s.GetTurns()) {
		return nil
	}
	s.LastTurn.Note = proto.CloneOf(note)
	return saveSession(tx, s)
}

// stoppedNote tells of p's wakeups stopped at now for why.
func stoppedNote(p Process, why wakesWhy, now time.Time) *apppb.TurnNote {
	listed := p.Wakeups[:min(len(p.Wakeups), maxNoted)]
	out := &apppb.WakeupsStopped{Reason: why.reason, Most: uint32(why.most), More: uint32(p.MoreWakeups + len(p.Wakeups) - len(listed)),
		Incomplete: p.WakeupsStale}
	for _, w := range listed {
		s := &apppb.ScheduledWakeup{Kind: w.GetKind(), DueMs: dueMs(w, now)}
		if len(w.GetSchedule()) <= maxNotedSchedule {
			s.Schedule = w.GetSchedule()
		}
		out.Wakeups = append(out.Wakeups, s)
	}
	return &apppb.TurnNote{AtMs: now.UnixMilli(), Kind: &apppb.TurnNote_WakeupsStopped{WakeupsStopped: out}}
}

// noteText is n in English, for who reads a session as text; empty where
// n is of a kind this Node does not know.
func noteText(n *apppb.TurnNote) string {
	w := n.GetWakeupsStopped()
	if w == nil {
		return ""
	}
	why := ""
	switch w.GetReason() {
	case apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_TOO_MANY:
		why = fmt.Sprintf(", as this machine keeps at most %d idle sessions with wakeups", w.GetMost())
	case apppb.WakeupsStopReason_WAKEUPS_STOP_REASON_MEMORY:
		why = ", as this machine was short of memory"
	}
	var each []string
	for _, s := range w.GetWakeups() {
		each = append(each, wakeupText(s))
	}
	if more := w.GetMore(); more > 0 {
		each = append(each, fmt.Sprintf("%d more", more))
	}
	incomplete := ""
	if w.GetIncomplete() {
		incomplete = "This list may be incomplete. "
	}
	return fmt.Sprintf("At %s Vandra stopped this session's idle process%s, and what it had scheduled: %s. %s"+
		"A message starts it again: recurring wakeups then come back, and one-time ones not yet due, but not those the agent set for itself.",
		noteTime(n.GetAtMs()), why, strings.Join(each, "; "), incomplete)
}

func wakeupText(w *apppb.ScheduledWakeup) string {
	text := "once"
	switch w.GetKind() {
	case apppb.WakeupKind_WAKEUP_KIND_RECURRING:
		text = "recurring"
	case apppb.WakeupKind_WAKEUP_KIND_SELF:
		text = "once, set by the agent for itself"
	}
	if s := w.GetSchedule(); s != "" && w.GetKind() == apppb.WakeupKind_WAKEUP_KIND_RECURRING {
		text += " (cron " + s + ")"
	}
	if w.GetDueMs() == 0 {
		return text + ", time unknown"
	}
	return text + ", due " + noteTime(w.GetDueMs())
}

func noteTime(ms int64) string { return time.UnixMilli(ms).Format("2006-01-02 15:04 -07:00") }
