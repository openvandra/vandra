package app

import (
	"cmp"
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func loadMessage(tx state.Tx, id string) (*apppb.Message, bool, error) {
	b, ok, err := tx.Get(messages, id)
	if err != nil || !ok {
		return nil, false, err
	}
	m := &apppb.Message{}
	return m, true, proto.Unmarshal(b, m)
}

// maxAwaiting bounds the asks a session shows waiting, and maxSettled
// those it shows settled; past them the oldest are left out.
const (
	maxAwaiting = 32
	maxSettled  = 8
)

// saveMessage writes m, reporting a message it settles.
func (a *App) saveMessage(tx state.Tx, m *apppb.Message) error {
	was, _, err := loadMessage(tx, m.GetId())
	if err != nil {
		return err
	}
	b, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	if err := tx.Put(messages, m.GetId(), b); err != nil {
		return err
	}
	if settledNow(was, m) {
		if err := a.messageSettled(tx, m); err != nil {
			return err
		}
	}
	return keepAsk(tx, m)
}

// waiting says whether an ask is one no reply has settled yet.
func waiting(s apppb.MessageStatus) bool {
	return s == apppb.MessageStatus_MESSAGE_STATUS_QUEUED || s == apppb.MessageStatus_MESSAGE_STATUS_DELIVERED
}

// keepAsk keeps ask m in its session's asks as it now stands.
func keepAsk(tx state.Tx, m *apppb.Message) error {
	if m.GetKind() != apppb.MessageKind_MESSAGE_KIND_ASK {
		return nil
	}
	s, err := loadSession(tx, m.GetSession())
	if err != nil {
		// Gone since: nothing to show.
		return nil
	}
	i := slices.IndexFunc(s.GetAsks(), func(a *apppb.Ask) bool { return a.GetMessage() == m.GetId() })
	if i >= 0 && s.Asks[i].GetStatus() == m.GetStatus() {
		return nil
	}
	if i >= 0 {
		s.Asks[i].Status = m.GetStatus()
	} else {
		s.Asks = append(s.Asks, &apppb.Ask{
			Message: m.GetId(), Target: m.GetTarget(), Started: m.GetStarted(), SinceMs: m.GetCreatedMs(), Status: m.GetStatus(), Call: m.GetCall(),
		})
		slices.SortStableFunc(s.Asks, func(x, y *apppb.Ask) int { return cmp.Compare(x.GetSinceMs(), y.GetSinceMs()) })
	}
	// The newest of each kind are kept.
	var open, settled int
	for j := len(s.Asks) - 1; j >= 0; j-- {
		if waiting(s.Asks[j].GetStatus()) {
			open++
			if open <= maxAwaiting {
				continue
			}
		} else {
			settled++
			if settled <= maxSettled {
				continue
			}
		}
		s.Asks = slices.Delete(s.Asks, j, j+1)
	}
	return saveSession(tx, s)
}

func loadInbound(tx state.Tx, id string) (*apppb.Inbound, bool, error) {
	b, ok, err := tx.Get(inbox, id)
	if err != nil || !ok {
		return nil, false, err
	}
	in := &apppb.Inbound{}
	return in, true, proto.Unmarshal(b, in)
}
