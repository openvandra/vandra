package app

import (
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	queuePrefix = "queue/"
	queueIndex  = "index"
)

func queueCollection(session string) string { return queuePrefix + session }

// sessionQueue is a session's queue as one transaction sees it: the index
// row, read once, and its entries, each in a row of its own, so changing
// one rewrites neither the others nor the session.
type sessionQueue struct {
	tx      state.Tx
	session string
	index   *apppb.QueueIndex
	// A turn transition publishes queue and session changes together in saveSession.
	withSession bool
}

func loadQueue(tx state.Tx, session string) (*sessionQueue, error) {
	q := &sessionQueue{tx: tx, session: session, index: &apppb.QueueIndex{}}
	b, ok, err := tx.Get(queueCollection(session), queueIndex)
	if err != nil || !ok {
		return q, err
	}
	return q, proto.Unmarshal(b, q.index)
}

func (q *sessionQueue) save() error {
	if !q.withSession {
		if err := q.publishStatus(nil, nil); err != nil {
			return err
		}
	}
	return q.writeIndex()
}

func (q *sessionQueue) writeIndex() error {
	return putMessage(q.tx, queueCollection(q.session), queueIndex, q.index)
}

// entry reads queued entry id.
func (q *sessionQueue) entry(id int64) (*apppb.QueuedMessage, error) {
	b, ok, err := q.tx.Get(queueCollection(q.session), turnID(id))
	if err != nil || !ok {
		return nil, err
	}
	m := &apppb.QueuedMessage{}
	return m, proto.Unmarshal(b, m)
}

// queued reads entry id if it is in the queue, else nil.
func (q *sessionQueue) queued(id int64) (*apppb.QueuedMessage, error) {
	if !slices.Contains(q.index.GetOrder(), id) {
		return nil, nil
	}
	return q.entry(id)
}

// entries reads the queue in order.
func (q *sessionQueue) entries() ([]*apppb.QueuedMessage, error) {
	out := make([]*apppb.QueuedMessage, 0, len(q.index.GetOrder()))
	for _, id := range q.index.GetOrder() {
		m, err := q.entry(id)
		if err != nil {
			return nil, err
		}
		if m != nil {
			out = append(out, m)
		}
	}
	return out, nil
}

// starting is the entry about to start, or nil.
func (q *sessionQueue) starting() *apppb.QueuedMessage { return q.index.GetStarting() }

func (q *sessionQueue) put(m *apppb.QueuedMessage) error {
	return putMessage(q.tx, queueCollection(q.session), turnID(m.GetId()), m)
}

func queuedBytes(m *apppb.QueuedMessage) int64 {
	return int64(len(m.GetText()) + len(m.GetCommand().GetCompact().GetInstructions()))
}

// full says whether one more entry m would take q past room: steering,
// kept in the index, counts as much as what is queued.
func (q *sessionQueue) full(m *apppb.QueuedMessage, room queueRoom) bool {
	entries := len(q.index.GetOrder()) + len(q.index.GetSteering())
	if q.starting().GetTranslation() != nil {
		entries++
	}
	return entries >= room.entries || q.held()+queuedBytes(m) > room.bytes
}

// Reserve room for a starting translation so Stop can always put it back.
func (q *sessionQueue) held() int64 {
	n := q.index.GetBytes()
	if q.starting().GetTranslation() != nil {
		n += queuedBytes(q.starting())
	}
	for _, s := range q.index.GetSteering() {
		n += queuedBytes(s)
	}
	return n
}

// add names m and keeps it: as the starting entry, or queued, first with
// ahead, within room.
func (q *sessionQueue) add(m *apppb.QueuedMessage, start, ahead bool, room queueRoom) error {
	if (!start || m.Translation != nil) && q.full(m, room) {
		return &state.Rejection{Code: "busy", Message: "a turn is running and the queue is full"}
	}
	q.index.Last++
	m.Id = q.index.GetLast()
	q.sent(m.GetSender(), m.GetSentId(), apppb.SentMessage_STATE_QUEUED, "")
	if start {
		m.StartReason = apppb.StartReason_START_REASON_DIRECT
		q.selectStarting(m)
		return q.save()
	}
	if err := q.put(m); err != nil {
		return err
	}
	switch {
	case ahead:
		q.index.Order = slices.Insert(q.index.Order, 0, m.GetId())
		q.index.Bytes += queuedBytes(m)
	default:
		q.index.Order = append(q.index.Order, m.GetId())
		q.index.Bytes += queuedBytes(m)
	}
	return q.save()
}

// unlink takes m out of the order, keeping its row.
func (q *sessionQueue) unlink(m *apppb.QueuedMessage) {
	q.index.Order = slices.DeleteFunc(q.index.Order, func(id int64) bool { return id == m.GetId() })
	q.index.Bytes -= queuedBytes(m)
	if len(q.index.Order) == 0 {
		q.index.Paused = false
		q.index.WaitingForSlot = false
		q.index.WaitingForEarlierWork = false
	}
}

// remove drops queued entry m.
func (q *sessionQueue) remove(m *apppb.QueuedMessage) error {
	q.finishFlowEntry(m.GetId(), "")
	q.sent(m.GetSender(), m.GetSentId(), apppb.SentMessage_STATE_REMOVED, "")
	q.unlink(m)
	if err := q.tx.Delete(queueCollection(q.session), turnID(m.GetId())); err != nil {
		return err
	}
	return q.save()
}

func (q *sessionQueue) selectStarting(m *apppb.QueuedMessage) {
	// A compaction run while paused keeps the pause, also one that waited
	// for a slot with the pause lifted (runWhenAdmitted).
	m.KeepQueuePaused = (q.index.GetPaused() || m.GetKeepQueuePaused()) && m.GetCommand().GetCompact() != nil
	q.index.WaitingForSlot = false
	q.index.Starting = m
}

// start makes queued entry m the starting one.
func (q *sessionQueue) start(m *apppb.QueuedMessage) error {
	q.selectStarting(m)
	q.unlink(m)
	if err := q.tx.Delete(queueCollection(q.session), turnID(m.GetId())); err != nil {
		return err
	}
	return q.save()
}

// clearStarting drops the starting entry, handed to the agent or
// cancelled before it was.
func (q *sessionQueue) clearStarting(turn string) error {
	q.finishFlowEntry(q.starting().GetId(), turn)
	q.index.Starting = nil
	q.index.WaitingForMemory = false
	return q.save()
}
