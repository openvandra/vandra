package app

import (
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A queue restored from an older Node may predate atomic setting changes.
func staleDraft(q *sessionQueue, e *apppb.QueuedMessage) bool {
	return e.GetTranslation() != nil && (stoppedDraft(e) || !proto.Equal(e.Translation.Settings, q.index.Translation))
}

func originalOnly(settings *apppb.TranslationSettings) bool {
	return settings == nil || baseLanguage(settings.Mine) == baseLanguage(settings.Ai)
}

// Rebind only drafts that have not crossed the handoff. Never let a
// settings change send an original or retry a previously failed message.
func (a *App) rebindDraft(q *sessionQueue, e *apppb.QueuedMessage) bool {
	d := e.GetTranslation()
	s := q.index.Translation
	if d == nil || proto.Equal(d.Settings, s) {
		return false
	}
	a.cancelTranslation(e)
	if originalOnly(s) || stoppedDraft(e) {
		e.Translation = heldDraft(s)
		q.index.Paused = true
	} else {
		e.Translation = draftTranslation(s, e.Text)
		if e.Translation != nil {
			e.Translation.Failed = d.Failed
			e.Translation.UnclosedFence = d.UnclosedFence
		}
	}
	return true
}

func (a *App) changeTranslation(q *sessionQueue, s *apppb.Session, settings *apppb.TranslationSettings) error {
	q.index.Translation = settings
	for _, id := range q.index.Order {
		m, err := q.entry(id)
		if err != nil {
			return err
		}
		if a.rebindDraft(q, m) {
			if err := q.put(m); err != nil {
				return err
			}
		}
	}
	var back []*apppb.QueuedMessage
	start := q.starting()
	a.rebindDraft(q, start)
	reset := stoppedDraft(start)
	if reset {
		stopped(s)
		q.withSession = true
		q.index.Starting = nil
		q.index.WaitingForMemory = false
		back = append(back, start)
	}
	waiting := q.index.Steering[:0]
	for _, m := range q.index.Steering {
		a.rebindDraft(q, m)
		if reset || stoppedDraft(m) {
			back = append(back, m)
		} else {
			waiting = append(waiting, m)
		}
	}
	q.index.Steering = waiting
	if err := q.restore(back); err != nil {
		return err
	}
	if err := saveIf(q.tx, s, reset); err != nil {
		return err
	}
	a.touch(s.Id)
	return nil
}

// Give a held draft a fresh revision even when translation is off. A stale
// "Send original" from another device cannot release a later revision.
func heldDraft(s *apppb.TranslationSettings) *apppb.TranslationDraft {
	return &apppb.TranslationDraft{Settings: s, Held: true, Attempt: uri.NewID().String()}
}

// Restore an unsent draft and remove it in the same transaction. A ready
// result may already be on its way to the agent.
func (a *App) restoreForRemoval(q *sessionQueue, s *apppb.Session, id int64) (*sessionQueue, error) {
	m := q.translating(id)
	if m.GetTranslation() == nil || m.Translation.Result != "" {
		return q, nil
	}
	a.cancelTranslation(m)
	m.Translation = heldDraft(q.index.Translation)
	q.index.Paused = true
	if err := a.changeTranslation(q, s, q.index.Translation); err != nil {
		return nil, err
	}
	return loadQueue(q.tx, s.Id)
}
