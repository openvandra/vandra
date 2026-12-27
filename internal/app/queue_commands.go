package app

import (
	"context"
	"slices"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) editQueued(tx state.Tx, peer keywire.Peer, m *apppb.EditQueued) error {
	if len(m.GetText()) > maxPrompt {
		return invalid("text must be at most 65536 bytes")
	}
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	queue, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	entry := queue.translating(m.Id)
	if m.Attempt != "" || entry.GetTranslation().GetFailed() {
		if entry == nil {
			entry, err = queue.queued(m.Id)
			if err != nil {
				return err
			}
		}
		if entry.GetTranslation().GetAttempt() != m.Attempt {
			return &state.Rejection{Code: "conflict", Message: "the translation draft changed"}
		}
	}
	queue, err = a.editableQueue(queue, s, m.Id)
	if err != nil {
		return err
	}
	q, err := queue.queued(m.GetId())
	if err != nil {
		return err
	}
	if q == nil {
		return &state.Rejection{Code: "not_found", Message: "no such queued message"}
	}
	if queue.flowEntry(q.Id) {
		if !device(peer) {
			return forbidden()
		}
		if !validFlowText(m.Text) {
			return invalid("a flow step needs non-blank text without NUL")
		}
	}
	if q.GetCommand() != nil {
		return invalid("a queued command has no text")
	}
	if q.GetWatch() != nil {
		return invalid("a watch wake cannot be edited")
	}
	if m.GetText() == "" && len(q.GetAttachments()) == 0 {
		return invalid("a message needs text or files")
	}
	grow := int64(len(m.GetText()) - len(q.GetText()))
	if queue.held()+grow > a.queueRoom().bytes {
		return &state.Rejection{Code: "busy", Message: "the queue is full"}
	}
	queue.index.Bytes += grow
	q.Text = m.GetText()
	if q.Translation != nil {
		q.Translation = heldDraft(queue.index.Translation)
		queue.index.Paused = true
	} else if !q.FlowStep && q.ViaToken == nil && len(q.Messages) == 0 {
		q.Translation, err = queue.newDraft(s, q.Text)
		if err != nil {
			return err
		}
	}
	if err := queue.put(q); err != nil {
		return err
	}
	if err := queue.save(); err != nil {
		return err
	}
	return saveIf(tx, s, wroteIn(s))
}

func (a *App) reorderCmd(_ context.Context, c state.Call) error {
	if !device(c.Peer) {
		return forbidden()
	}
	var m apppb.ReorderQueue
	if proto.Unmarshal(c.Payload, &m) != nil {
		return invalid("malformed reorder")
	}
	return a.reorderQueue(c, &m)
}
func (a *App) reorderQueue(c state.Call, m *apppb.ReorderQueue) error {
	tx := c.Tx
	if len(m.GetIds()) > a.queueRoom().entries {
		return invalid("the queue has fewer messages than that")
	}
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	if len(m.GetIds()) != len(q.index.GetOrder()) {
		return invalid("ids must name every queued message exactly once")
	}
	left := make(map[int64]bool, len(q.index.GetOrder()))
	for _, id := range q.index.GetOrder() {
		left[id] = true
	}
	for _, id := range m.GetIds() {
		if !left[id] {
			return invalid("ids must name every queued message exactly once")
		}
		delete(left, id)
	}
	if !q.orderedFlow(m.Ids) {
		return invalid("keep the flow steps in order")
	}
	entries, err := q.entries()
	if err != nil {
		return err
	}
	for i, e := range entries {
		to := slices.Index(m.Ids, e.Id)
		for _, other := range entries[:i] {
			if slices.Index(m.Ids, other.Id) < to || (e.GetCommand().GetCompact() == nil && other.GetCommand().GetCompact() == nil) {
				continue
			}
			if err := q.decision(s, e, "reorder", "owner_override"); err != nil {
				return err
			}
			if err := q.put(e); err != nil {
				return err
			}

			break
		}
	}
	q.index.Order = slices.Clone(m.GetIds())
	return q.save()
}
