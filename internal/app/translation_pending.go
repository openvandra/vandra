package app

import (
	"slices"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func pendingKey(id int64) string { return "translation:pending:" + turnID(id) }

func (q *sessionQueue) pendingRoom(room queueRoom, entry *apppb.QueuedMessage) (bool, error) {
	order, err := q.copyRows().cacheOrder(pendingOrder)
	if err != nil {
		return false, err
	}
	for _, slot := range order.Slots {
		room.bytes -= int64(slot.Size)
	}
	return len(order.Slots) < room.entries && room.bytes >= int64(len(entry.Text)+len(entry.Translation.Result)), nil
}

func (q *sessionQueue) setPending(id int64, copy *apppb.TranslationCopy) error {
	order, err := q.copyRows().cacheOrder(pendingOrder)
	if err != nil {
		return err
	}
	name, key := translationsOf(q.session), pendingKey(id)
	order.Slots = slices.DeleteFunc(order.Slots, func(slot *apppb.TranslationSlot) bool { return slot.Key == key })
	if copy == nil {
		err = q.tx.Delete(name, key)
	} else {
		// A steer may be the first translation stored for this session.
		if _, ok, err := q.tx.Get(translationUsage, q.session); err != nil {
			return err
		} else if !ok {
			if err := putMessage(q.tx, translationUsage, q.session, &apppb.TranslationUsage{}); err != nil {
				return err
			}
		}
		order.Slots = append(order.Slots, &apppb.TranslationSlot{Key: key, Size: uint32(proto.Size(copy))})
		err = putMessage(q.tx, name, key, copy)
	}
	if err != nil {
		return err
	}
	return putMessage(q.tx, name, pendingOrder, order)
}

func (q *sessionQueue) settleTranslation(id int64, status apppb.SentMessage_State) error {
	copy, err := q.copyRows().readCopy(pendingKey(id))
	if err != nil || copy == nil {
		return err
	}
	copy.Delivering = false
	if status == apppb.SentMessage_STATE_UNCONFIRMED {
		copy.Uncertain = true
		return q.setPending(id, copy)
	}
	if err := q.setPending(id, nil); err != nil || status == apppb.SentMessage_STATE_QUEUED {
		return err
	}
	copy.Guest = nil
	copy.Uncertain = false
	return q.keepTranslation(copy)
}

func (q *sessionQueue) dismissPending(peer keywire.Peer, id int64) error {
	copy, err := q.copyRows().readCopy(pendingKey(id))
	if err != nil {
		return err
	}
	if !device(peer) && !ownsGuest(copy.GetGuest(), peer) {
		return forbidden()
	}
	if !copy.GetUncertain() {
		return &state.Rejection{Code: "conflict", Message: "delivery is no longer awaiting a decision"}
	}
	return q.setPending(id, nil)
}
