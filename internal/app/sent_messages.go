package app

import (
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// Each sender keeps 64 outcomes per session, matching the web outbox's
// maxTaken per device, so a busy second device cannot evict its retained
// copies' outcomes during their 60-second window. The session also caps
// senders at 16, grouped least recently active first for eviction.
const (
	maxSentMessages = 64
	maxSentSenders  = 16
)

func (q *sessionQueue) hasReceipt(sender, id string) bool {
	return id != "" && slices.ContainsFunc(q.index.Sent, func(v *apppb.SentMessage) bool {
		return v.Sender == sender && v.SentId == id
	})
}

func (q *sessionQueue) sent(sender, id string, status apppb.SentMessage_State, turn string) {
	if id == "" {
		return
	}
	var own, others []*apppb.SentMessage
	senders := map[string]struct{}{}
	var found bool
	for _, m := range q.index.Sent {
		if m.GetSender() != sender {
			others = append(others, m)
			senders[m.GetSender()] = struct{}{}
			continue
		}
		if m.GetSentId() == id {
			m.State, m.Turn = status, turn
			found = true
		}
		own = append(own, m)
	}
	if !found {
		own = append(own, &apppb.SentMessage{Sender: sender, SentId: id, State: status, Turn: turn})
	}
	if len(own) > maxSentMessages {
		own = own[len(own)-maxSentMessages:]
	}
	if len(senders) >= maxSentSenders {
		oldest := others[0].GetSender()
		others = slices.DeleteFunc(others, func(m *apppb.SentMessage) bool { return m.GetSender() == oldest })
	}
	q.index.Sent = append(others, own...)
}

func recordSent(tx state.Tx, session, sender, id string, status apppb.SentMessage_State, turn string) error {
	if id == "" {
		return nil
	}
	q, err := loadQueue(tx, session)
	if err != nil {
		return err
	}
	q.sent(sender, id, status, turn)
	return q.save()
}
