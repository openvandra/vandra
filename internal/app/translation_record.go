package app

import (
	"context"
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (r *replyTranslations) consume(window *replyRange) bool {
	if !slices.Equal(r.epoch, window.epoch) {
		r.epoch = window.epoch
		r.next = window.start
	}
	r.next = max(r.next, window.start)
	for r.next < window.head {
		page, err := r.app.transcripts.readLog(r.ctx, transcript(r.session), r.next, 32, 1<<20)
		if err != nil || !slices.Equal(page.Epoch[:], window.epoch) {
			return false
		}
		if r.next < page.Start {
			r.next = page.Start
			continue
		}
		if len(page.Entries) == 0 {
			return false
		}
		for _, data := range page.Entries {
			if r.next >= window.head {
				break
			}
			if r.ctx.Err() != nil {
				return false
			}
			var it apppb.Item
			if proto.Unmarshal(data, &it) == nil && it.GetAgent() != nil && it.Id != "" && len(it.Id) <= maxItemID && it.GetAgent().Text != "" {
				r.process(replySnapshot(&it, true))
			}
			r.next++
		}
	}
	return true
}

func (r *replyTranslations) store(copy *apppb.TranslationCopy, sourceAt, textAt int) bool {
	return r.app.srv.Update(r.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, r.session)
		if err != nil || !proto.Equal(q.index.Translation, r.settings) {
			return errTranslation
		}
		if t, _, err := loadTurn(tx, r.session, r.turn); err != nil || t.GetRewound() {
			return errTranslation
		}
		return q.writeCopy(copyKey(copy), copy, sourceAt, textAt)
	}) == nil
}

// Remember work at the same commit as the turn end. Restart only ever
// reads that turn's transcript, never submits a prompt to the agent.
const pendingReplies = "pending-reply-translations"

func (r *replyTranslations) remember(tx state.Tx) error {
	if r == nil {
		return nil
	}
	return putMessage(tx, pendingReplies, turnName(r.session, r.turn), &apppb.PendingReplyTranslation{
		SessionId: r.session, Turn: r.turn, Settings: r.settings,
	})
}

func (r *replyTranslations) forget() {
	if r.ctx.Err() != nil {
		return
	}
	_ = r.app.srv.Update(r.ctx, func(tx state.Tx) error {
		return tx.Delete(pendingReplies, turnName(r.session, r.turn))
	})
}

func (a *App) recoverReplies(ctx context.Context) {
	if a.ProcessText == nil {
		return
	}
	_ = a.eachEntity(ctx, pendingReplies, func(data []byte) {
		var marker apppb.PendingReplyTranslation
		if proto.Unmarshal(data, &marker) != nil {
			return
		}
		r := newReplies(a, ctx, marker.SessionId, marker.Turn, marker.Settings)
		if r == nil {
			return
		}
		var record *apppb.Turn
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			q, err := loadQueue(tx, r.session)
			if err != nil || !proto.Equal(q.index.Translation, r.settings) {
				return err
			}
			record, _, err = loadTurn(tx, r.session, r.turn)
			return err
		}); err != nil {
			return
		}
		if record != nil && !record.Rewound && record.End != nil {
			r.recorded(record, record.Epoch, record.GetEnd(), true)
		} else {
			r.forget()
		}
	})
}
