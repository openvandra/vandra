package app

import (
	"crypto/rand"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

// Keep the physical FIFO intact until dispatch. A policy change therefore
// takes effect even for urgent requests that were already waiting.
type queueChoice struct {
	next    *apppb.QueuedMessage
	urgent  bool
	barrier bool
	crosses bool
}

func (q *sessionQueue) choose(s *apppb.Session, target *apppb.QueuedMessage) (queueChoice, error) {
	var c queueChoice
	enabled, err := promotion(q.tx, s)
	if err != nil {
		return c, err
	}
	entries, err := q.entries()
	if err != nil {
		return c, err
	}
	if target != nil && target.Id == 0 {
		entries = append(entries, target)
	}
	// Only an owner override can leave a decision on a waiting row.
	// An urgent promotion records its decision as it removes the row.
	// A checkpoint blocks the rest of its flow, but unrelated work
	// and compactions keep their normal priority.
	paused := nextFlowStep(q.index.Flow).GetPauseBefore()
	pinned := false
	before := true
	for i, m := range entries {
		if c.next == nil && (!paused || !m.FlowStep) {
			c.next = m
			pinned = m.DecisionId != ""
		}
		if target != nil && m.Id == target.Id {
			before = false
			if i > 0 && m.GetCommand().GetCompact() != nil {
				c.crosses = true
			}
		}
		if m.GetCommand().GetCompact() == nil {
			continue
		}
		c.barrier = true
		if before {
			c.crosses = true
		}
		if enabled && (!pinned || m == c.next) && priorityOf(m) == "urgent" && !c.urgent {
			c.next = m
			c.urgent = true
		}
	}
	if target != nil && (c.urgent || pinned) {
		c.crosses = c.next.Id != target.Id
	}
	return c, nil
}

func (q *sessionQueue) decision(s *apppb.Session, m *apppb.QueuedMessage, entry, reason string) error {
	at := slices.Index(q.index.Order, m.Id)
	if at < 0 {
		at = len(q.index.Order)
	}
	m.DecisionId = rand.Text()
	e := sessionEvent(s)
	e.Payload = &apppb.Event_QueueDecision{QueueDecision: &apppb.QueueDecision{
		DecisionId: m.DecisionId, QueueId: m.Id, OriginalPosition: uint32(at + 1), TriggerSource: sourceName(m.TriggerSource), Entry: entry, Reason: reason}}
	_, err := emit(q.tx, e)
	return err
}

func (q *sessionQueue) promote(s *apppb.Session, m *apppb.QueuedMessage, reason apppb.StartReason) error {
	if len(q.index.Order) == 0 || q.index.Order[0] == m.Id {
		return nil
	}
	return q.decision(s, m, strings.ToLower(strings.TrimPrefix(reason.String(), "START_REASON_")), "urgent")
}
