package app

import (
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

// settle records in, a reply, on the ask it answers. An agent waiting for
// it takes it; otherwise it goes to the asking session as a message. A
// notice settles the ask as failed instead, going nowhere else.
func (a *App) settle(tx state.Tx, in *apppb.Inbound) error {
	ask, err := a.parseIn(in.GetReplyTo(), uri.KindMessage)
	if err != nil {
		return err
	}
	if !a.local(ask) {
		return invalid("a reply goes to the Node of the ask it answers")
	}
	m, ok, err := loadMessage(tx, ask.Message.String())
	if err != nil {
		return err
	}
	owner := ask.Session.String()
	if ask.Device != (uri.ID{}) {
		owner = deviceOwner(ask.Device)
	}
	if !ok || m.GetKind() != apppb.MessageKind_MESSAGE_KIND_ASK || m.GetTo() != in.GetFrom().GetUri() || owner != m.GetSession() {
		return &state.Rejection{Code: "not_found", Message: "no such ask"}
	}
	if m.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_REPLIED || m.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_FAILED {
		return nil
	}
	if in.GetKind() == apppb.MessageKind_MESSAGE_KIND_NOTICE {
		m.Status, m.Error = apppb.MessageStatus_MESSAGE_STATUS_FAILED, in.GetText()
		if ask.Device == (uri.ID{}) {
			a.unpend(m)
		}
		return a.saveMessage(tx, m)
	}
	m.Status, m.Reply, m.RepliedMs, m.Error, m.ReplyUri = apppb.MessageStatus_MESSAGE_STATUS_REPLIED, in.GetText(), time.Now().UnixMilli(), "", in.GetUri()
	m.Taken = a.take(m.GetId())
	if ask.Device == (uri.ID{}) || m.GetTaken() {
		a.unpend(m)
	}
	if err := a.saveMessage(tx, m); err != nil {
		return err
	}
	if m.GetTaken() || ask.Device != (uri.ID{}) {
		return nil
	}
	// A reply ends the ask it answers, so the turn it starts is as deep in
	// a chain of asks as the turn that asked: going back and forth with
	// one session never adds up to a long chain.
	in.Session, in.Hops = m.GetSession(), max(m.GetHops(), 1)-1
	reply, err := a.parseIn(in.GetUri(), uri.KindMessage)
	if err != nil {
		return err
	}
	return a.hand(tx, reply.Message.String(), in)
}
