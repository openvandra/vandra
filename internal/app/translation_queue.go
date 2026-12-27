package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type translationWork struct {
	mu     sync.Mutex
	active map[string]context.CancelFunc
	pools  map[string]*translationPool
}

// One waiter at most per admitted session. The translation deadline
// starts after the endpoint has room, never while waiting for capacity.
type translationPool struct {
	slots chan struct{}
	users int
}

// A stopped draft remains editable in the queue. It has no active
// attempt until a person explicitly runs that entry again.
func stoppedDraft(e *apppb.QueuedMessage) bool {
	return e.GetTranslation().GetHeld()
}

func (q *sessionQueue) parkTranslation() error {
	m := q.starting()
	m.Translation = heldDraft(q.index.Translation)
	q.index.Starting = nil
	q.index.WaitingForMemory = false
	q.index.Paused = true
	q.withSession = true
	return q.restore([]*apppb.QueuedMessage{m})
}

func (q *sessionQueue) translating(id int64) *apppb.QueuedMessage {
	if e := q.starting(); e != nil && e.Id == id {
		return e
	}
	for _, e := range q.index.Steering {
		if e.Id == id {
			return e
		}
	}
	return nil
}

// Await only the selected entry. Its durable id survives restoration of
// rejected steers, while an edit or explicit retry gets a new attempt.
func (a *App) awaitText(ctx context.Context, q *sessionQueue, e *apppb.QueuedMessage) bool {
	d := e.GetTranslation()
	if d == nil || d.Result != "" && proto.Equal(q.index.Translation, d.Settings) {
		return false
	}
	if d.Failed {
		return true
	}
	jobs := &a.translationWork
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	if jobs.active == nil {
		jobs.active = map[string]context.CancelFunc{}
		jobs.pools = map[string]*translationPool{}
	}
	if jobs.active[d.Attempt] != nil {
		return true
	}
	provider := d.Settings.Provider
	pool := jobs.pools[provider]
	if pool == nil {
		pool = &translationPool{slots: make(chan struct{}, 16)}
		jobs.pools[provider] = pool
	}
	pool.users++
	e = proto.CloneOf(e)
	d = e.Translation
	worker, cancel := context.WithCancel(ctx)
	jobs.active[d.Attempt] = cancel
	id := q.session
	a.turns.Go(func() {
		defer func() {
			cancel()
			jobs.mu.Lock()
			delete(jobs.active, d.Attempt)
			pool.users--
			if pool.users == 0 {
				delete(jobs.pools, provider)
			}
			jobs.mu.Unlock()
			a.touch(id)
		}()
		select {
		case pool.slots <- struct{}{}:
			defer func() { <-pool.slots }()
		case <-worker.Done():
			return
		}
		if worker.Err() != nil {
			return
		}
		files := make([]*apppb.Attachment, len(e.Attachments))
		for i, f := range e.Attachments {
			files[i] = proto.CloneOf(f)
		}
		result, err := a.translate(worker, id, d.Settings, "out", e.Text, files)
		if worker.Err() != nil {
			return
		}
		save, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		saveErr := a.srv.Update(save, func(tx state.Tx) error {
			current, loadErr := loadQueue(tx, id)
			if loadErr != nil {
				return loadErr
			}
			m := current.translating(e.Id)
			draft := m.GetTranslation()
			if draft.GetAttempt() != d.Attempt {
				return nil
			}
			if err != nil || !proto.Equal(current.index.Translation, d.Settings) {
				draft.Failed = true
				draft.UnclosedFence = err == errUnclosedFence
			} else {
				draft.Result = result
				for _, f := range files {
					draft.Positions = append(draft.Positions, f.At)
				}
			}
			command, checkErr := translatedCommand(tx, id, draft.Result)
			if checkErr != nil {
				return checkErr
			}
			if command {
				draft.Failed = true
				draft.Result = ""
				draft.Positions = nil
			}
			return current.save()
		})
		if saveErr != nil && worker.Err() == nil {
			slog.Warn("could not save translation result; draft remains pending")
		}
	})
	return true
}

func (a *App) cancelTranslation(e *apppb.QueuedMessage) {
	jobs := &a.translationWork
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	if cancel := jobs.active[e.GetTranslation().GetAttempt()]; cancel != nil {
		cancel()
	}
}

// Only at the handoff does the canonical agent prompt replace the draft.
func (q *sessionQueue) handOver(e *apppb.QueuedMessage, turn string, steer bool) (*apppb.QueuedMessage, error) {
	d := e.GetTranslation()
	if d == nil {
		return e, nil
	}
	sent := proto.CloneOf(e)
	sent.Text, sent.Translation = d.Result, nil
	for i, pos := range d.Positions {
		sent.Attachments[i].At = pos
	}
	if e.Text != sent.Text || steer {
		copy := &apppb.TranslationCopy{Outgoing: true, Turn: turn, Entry: e.Id, Source: sent.Text, Text: e.Text, Steer: steer, Delivering: steer}
		if steer {
			copy.Guest = e.Guest
		}
		for _, f := range e.Attachments {
			copy.Positions = append(copy.Positions, f.At)
		}
		return sent, q.keepTranslation(copy)
	}
	return sent, nil
}

// Queue contents take precedence over optional display copies, including
// when a guest's view combines queue entries that have their own rows.
func fitTranslations(row proto.Message, copies []*apppb.TranslationCopy) []*apppb.TranslationCopy {
	if len(copies) == 0 {
		return copies
	}
	excess := proto.Size(row) - state.DefaultLimits().MaxValue
	for excess > 0 && len(copies) > 0 {
		excess -= proto.Size(copies[0]) + 2
		copies = copies[1:]
	}
	return copies
}
