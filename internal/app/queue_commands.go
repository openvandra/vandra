package app

import (
	"slices"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

func (a *App) editQueued(tx state.Tx, m *apppb.EditQueued) error {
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
	q, err := queue.queued(m.GetId())
	if err != nil {
		return err
	}
	if q == nil {
		return &state.Rejection{Code: "not_found", Message: "no such queued message"}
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
	size := queue.index.GetBytes() + int64(len(m.GetText())-len(q.GetText()))
	if size > maxQueuedBytes {
		return &state.Rejection{Code: "busy", Message: "the queue is full"}
	}
	queue.index.Bytes = size
	q.Text = m.GetText()
	if err := queue.put(q); err != nil {
		return err
	}
	if err := queue.save(); err != nil {
		return err
	}
	return saveIf(tx, s, wroteIn(s))
}

func (a *App) reorderQueue(tx state.Tx, m *apppb.ReorderQueue) error {
	if len(m.GetIds()) > maxQueued {
		return invalid("queue must have at most 16 messages")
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
	q.index.Order = slices.Clone(m.GetIds())
	return q.save()
}
