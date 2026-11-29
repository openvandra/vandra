package app

import (
	"bytes"
	"context"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

// maxSaidRead bounds what is read of a turn to find what it last said.
const maxSaidRead = 16 << 20

// lastSaid is the last thing the agent said in turn r of session, read
// from its transcript up to head; empty if it said nothing or the
// transcript moved on to another epoch.
func (a *App) lastSaid(ctx context.Context, session string, r *apppb.Turn, epoch []byte, head uint64) string {
	// A first turn starts before its transcript has an epoch.
	if !bytes.Equal(r.GetEpoch(), epoch) && r.GetStart() != 0 {
		return ""
	}
	said, read := "", 0
	for from := r.GetStart(); from < head && read < maxSaidRead; {
		page, err := a.transcripts.readLog(ctx, transcript(session), from, 256, 1<<20)
		if err == nil && from < page.Start {
			from = page.Start
			continue
		}
		if err != nil || !bytes.Equal(page.Epoch[:], epoch) || len(page.Entries) == 0 {
			return said
		}
		for _, b := range page.Entries {
			read += len(b)
			var it apppb.Item
			if proto.Unmarshal(b, &it) == nil && it.GetAgent() != nil {
				said = it.GetAgent().GetText()
			}
		}
		from += uint64(len(page.Entries))
	}
	return said
}

// settleCarried settles the messages a turn of session carried, which ended at
// status having last said said: each ask among them gets a reply.
func (a *App) settleCarried(tx state.Tx, session string, ids []string, status apppb.TurnStatus, said, why string) error {
	// Without an answer the ask is settled as failed, by a notice that
	// starts no turn of the asking session. It says why, and that the
	// session goes on from where it stopped when sent another message, so
	// the asker can have it carry on.
	kind, text := apppb.MessageKind_MESSAGE_KIND_REPLY, said
	if status != apppb.TurnStatus_TURN_STATUS_COMPLETED || said == "" {
		kind, text = apppb.MessageKind_MESSAGE_KIND_NOTICE, "No answer: "+unanswered(status)
		if why != "" {
			text += " " + truncate(why, maxNoticeWhy)
		}
		if status != apppb.TurnStatus_TURN_STATUS_COMPLETED && status != apppb.TurnStatus_TURN_STATUS_CANCELLED {
			text += " " + resumeHint
		}
	}
	for _, id := range ids {
		in, ok, err := loadInbound(tx, id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := tx.Delete(inbox, id); err != nil {
			return err
		}
		if in.GetKind() != apppb.MessageKind_MESSAGE_KIND_ASK {
			continue
		}
		if err := a.queueReply(tx, session, in, kind, text); err != nil {
			return err
		}
	}
	return nil
}

// maxNoticeWhy bounds the reason a notice gives.
const maxNoticeWhy = 1024

// resumeHint says how a session whose turn did not finish carries on.
const resumeHint = "What it did is kept: send it a message, such as asking it to continue, and it goes on from there. If the failure looks passing (a service busy, unavailable or rate limited), wait a minute before you do."

func unanswered(status apppb.TurnStatus) string {
	switch status {
	case apppb.TurnStatus_TURN_STATUS_COMPLETED:
		return "the session said nothing."
	case apppb.TurnStatus_TURN_STATUS_CANCELLED:
		return "the session's turn was stopped."
	case apppb.TurnStatus_TURN_STATUS_INTERRUPTED:
		return "the session's Node stopped."
	}
	return "the session's turn failed."
}

// queueReply records session's reply to in for the outbox to deliver.
func (a *App) queueReply(tx state.Tx, session string, in *apppb.Inbound, kind apppb.MessageKind, text string) error {
	if len(text) > maxMessageText {
		text = text[:maxMessageText]
	}
	now := time.Now()
	m := &apppb.Message{Id: uri.NewID().String(), Session: session, To: in.GetFrom().GetUri(), Kind: kind,
		Text: text, ReplyTo: in.GetUri(), CreatedMs: now.UnixMilli(), Status: apppb.MessageStatus_MESSAGE_STATUS_QUEUED,
		Target: in.GetFrom(), Hops: in.GetHops(), RetryMs: now.UnixMilli(), ExpiresMs: now.Add(expireAfter).UnixMilli()}
	if err := saveMessage(tx, m); err != nil {
		return err
	}
	a.mu.Lock()
	a.outbox[m.GetId()] = struct{}{}
	a.mu.Unlock()
	signal(a.outboxPoke)
	return nil
}
