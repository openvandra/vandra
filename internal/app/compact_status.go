package app

import (
	"context"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Changes in queue position need a status event even if the running
// session's own row did not change.
func (q *sessionQueue) updatePending() error {
	status, err := q.compactStatus(nil)
	if err != nil {
		return err
	}
	pending := &apppb.CompactStatus{Count: status.Count, Pending: status.Pending}
	if proto.Equal(q.index.Compactions, pending) {
		return nil
	}
	previous := q.index.Compactions
	q.index.Compactions = pending
	if previous == nil && pending.GetCount() == 0 {
		return nil
	}
	s, err := loadSession(q.tx, q.session)
	if err != nil {
		return err
	}
	return emitStatus(q.tx, s, []string{"compactions"}, q)
}

func emitStatus(tx state.Tx, s *apppb.Session, changed []string, q *sessionQueue) error {
	status, err := q.compactStatus(s)
	if err != nil {
		return err
	}
	e := sessionEvent(s)
	e.Payload = &apppb.Event_SessionStatus{SessionStatus: &apppb.SessionStatus{
		Running: sessionRunning(s.State), Quiet: s.QuietSinceMs != 0, Retry: s.Retry != nil, Elsewhere: s.Elsewhere != nil, Background: uint32(len(s.Background)), Changed: changed, Compactions: status}}
	_, err = emit(tx, e)
	return err
}

// Read the bounded queue index only for sessions that survive scope and limit.
func (l sessionLister) addPending(ctx context.Context, s *apppb.ListedSession) error {
	row, ok, err := l.a.srv.Get(ctx, queueCollection(s.Id), queueIndex)
	if err != nil || !ok {
		return err
	}
	var index apppb.QueueIndex
	if err := proto.Unmarshal(row.Data, &index); err != nil {
		return err
	}
	if index.Compactions == nil && len(index.Order) > 0 {
		// An existing queue can predate the compact summary.
		return l.a.srv.Update(ctx, func(tx state.Tx) error {
			q, err := loadQueue(tx, s.Id)
			if err != nil {
				return err
			}
			index.Compactions, err = q.compactStatus(nil)
			if err == nil {
				s.Compactions.Pending = index.Compactions.Pending
				s.Compactions.Count = index.Compactions.Count
			}
			return err
		})
	}
	s.Compactions.Pending = index.Compactions.GetPending()
	s.Compactions.Count = proto.Uint32(index.Compactions.GetCount())
	return nil
}
