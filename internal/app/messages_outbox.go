package app

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// keepMessages and maxMessages bound the messages kept: none older,
	// at most so many, the oldest dropped first. Queued ones stay.
	keepMessages = 30 * 24 * time.Hour
	maxMessages  = 10000
	pruneEvery   = time.Hour
)

// outboxLoop tries again the messages whose Nodes could not be reached,
// until each is delivered or expires, and drops old messages.
func (a *App) outboxLoop(ctx context.Context) {
	if err := a.loadOutbox(ctx); err != nil {
		return
	}
	a.failRemovedOnStartup(ctx)
	tick := time.NewTicker(retryAfter)
	defer tick.Stop()
	pruned := time.Time{}
	for {
		if time.Since(pruned) >= pruneEvery {
			_ = a.pruneMessages(ctx)
			pruned = time.Now()
		}
		a.retryOutbox(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-a.outboxPoke:
		}
	}
}

// loadOutbox finds the messages left queued when the Node last stopped.
func (a *App) loadOutbox(ctx context.Context) error {
	var after uint64
	for {
		page, err := a.srv.Read(ctx, messages, after, 256, 4<<20)
		if err != nil {
			return err
		}
		a.mu.Lock()
		for _, e := range page.Rows {
			after = e.Version
			var m apppb.Message
			if e.Deleted || proto.Unmarshal(e.Data, &m) != nil {
				continue
			}
			switch m.GetStatus() {
			case apppb.MessageStatus_MESSAGE_STATUS_QUEUED:
				a.outbox[m.GetId()] = m.GetCreatedMs()
				fallthrough
			case apppb.MessageStatus_MESSAGE_STATUS_DELIVERED:
				if m.GetKind() == apppb.MessageKind_MESSAGE_KIND_ASK {
					if a.pendingAsks[m.GetSession()] == nil {
						a.pendingAsks[m.GetSession()] = map[string]struct{}{}
					}
					a.pendingAsks[m.GetSession()][m.GetId()] = struct{}{}
				}
			default:
				if _, isDev := deviceOwnerID(m.GetSession()); isDev && m.GetKind() == apppb.MessageKind_MESSAGE_KIND_ASK && !m.GetTaken() {
					if a.pendingAsks[m.GetSession()] == nil {
						a.pendingAsks[m.GetSession()] = map[string]struct{}{}
					}
					a.pendingAsks[m.GetSession()][m.GetId()] = struct{}{}
				}
			}
		}
		a.mu.Unlock()
		if len(page.Rows) == 0 || after >= page.Head {
			return nil
		}
	}
}

func (a *App) retryOutbox(ctx context.Context) {
	a.mu.Lock()
	ids := make([]string, 0, len(a.outbox))
	for id := range a.outbox {
		// One being tried, or not yet recorded, is its sender's to settle.
		if _, busy := a.delivering[id]; !busy {
			ids = append(ids, id)
		}
	}
	a.mu.Unlock()
	now := time.Now()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		m, err := a.message(ctx, id)
		if err != nil {
			a.dequeue(id)
			continue
		}
		switch {
		case m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_QUEUED:
			a.dequeue(id)
		case now.UnixMilli() >= m.GetExpiresMs():
			_, _ = a.conclude(ctx, id, apppb.MessageStatus_MESSAGE_STATUS_FAILED, "its Node could not be reached in time")
		case now.UnixMilli() >= m.GetRetryMs():
			m, err = a.deliverOut(ctx, id)
			if err == nil && m.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
				_ = a.srv.Update(ctx, func(tx state.Tx) error {
					m, ok, err := loadMessage(tx, id)
					if err != nil || !ok || m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
						return err
					}
					m.RetryMs = time.Now().Add(retryAfter).UnixMilli()
					return a.saveMessage(tx, m)
				})
			}
		}
	}
}

// pruneMessages drops the messages past keeping.
func (a *App) pruneMessages(ctx context.Context) error {
	type kept struct {
		id      string
		created int64
	}
	var all []kept
	var drop []string
	cutoff := time.Now().Add(-keepMessages).UnixMilli()
	var after uint64
	for {
		page, err := a.srv.Read(ctx, messages, after, 256, 4<<20)
		if err != nil {
			return err
		}
		for _, e := range page.Rows {
			after = e.Version
			var m apppb.Message
			if e.Deleted || proto.Unmarshal(e.Data, &m) != nil || m.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
				continue
			}
			if m.GetCreatedMs() < cutoff {
				drop = append(drop, m.GetId())
			} else {
				all = append(all, kept{m.GetId(), m.GetCreatedMs()})
			}
		}
		if len(page.Rows) == 0 || after >= page.Head {
			break
		}
	}
	if len(all) > maxMessages {
		slices.SortFunc(all, func(x, y kept) int { return cmp.Compare(x.created, y.created) })
		for _, k := range all[:len(all)-maxMessages] {
			drop = append(drop, k.id)
		}
	}
	for chunk := range slices.Chunk(drop, 256) {
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			for _, id := range chunk {
				if err := tx.Delete(messages, id); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
