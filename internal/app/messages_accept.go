package app

import (
	"context"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxMessageText bounds what one message says.
	maxMessageText = 64 << 10
	// maxHops only stops sessions that set each other off without end;
	// no conversation of sessions comes near it.
	maxHops = 10000
)

// accept takes d, which node sent, for a session of this Node: a reply
// settles the ask it answers, anything else goes to the session's agent.
func (a *App) accept(tx state.Tx, node keywire.NodeID, d *apppb.Deliver) error {
	m, err := a.parseIn(d.GetUri(), uri.KindMessage)
	if err != nil {
		return err
	}
	if m.Device != (uri.ID{}) {
		from, err := a.parseIn(d.GetFrom().GetUri(), uri.KindDevice)
		if err != nil {
			return err
		}
		if m.Node != uri.ID(node) || from.Node != m.Node || from.Device != m.Device {
			return &state.Rejection{Code: "forbidden", Message: "a Node delivers only what its own devices send"}
		}
	} else {
		from, err := a.parseIn(d.GetFrom().GetUri(), uri.KindSession)
		if err != nil {
			return err
		}
		if m.Node != uri.ID(node) || from.Node != m.Node || from.Session != m.Session {
			return &state.Rejection{Code: "forbidden", Message: "a Node delivers only what its own sessions send"}
		}
	}
	switch {
	case len(d.GetText()) > maxMessageText:
		return &state.Rejection{Code: "too_large", Message: "a message says at most 64 KiB"}
	case d.GetHops() > maxHops:
		return &state.Rejection{Code: "too_many_hops", Message: "the chain of asks is too long"}
	}
	// The Node it came from is named here, as this one's roster knows it.
	d.From.Node = a.nodeName(node)
	in := &apppb.Inbound{Uri: d.GetUri(), Kind: d.GetKind(), Text: d.GetText(), ReplyTo: d.GetReplyTo(),
		Session: d.GetTo(), From: d.GetFrom(), ReceivedMs: time.Now().UnixMilli(), Hops: d.GetHops()}
	switch d.GetKind() {
	case apppb.MessageKind_MESSAGE_KIND_REPLY:
		return a.settle(tx, in)
	case apppb.MessageKind_MESSAGE_KIND_NOTICE:
		if d.GetReplyTo() != "" {
			return a.settle(tx, in)
		}
		return a.hand(tx, m.Message.String(), in)
	case apppb.MessageKind_MESSAGE_KIND_MESSAGE, apppb.MessageKind_MESSAGE_KIND_ASK:
		return a.hand(tx, m.Message.String(), in)
	}
	return invalid("unknown kind of message")
}

// hand gives in to its session's agent: it starts a turn, or follows the
// running one.
func (a *App) hand(tx state.Tx, id string, in *apppb.Inbound) error {
	if _, ok, err := tx.Get(inbox, id); err != nil || ok {
		return err
	}
	s, err := loadSession(tx, in.GetSession())
	if err != nil {
		return err
	}
	// A reply to an archived session's ask stays with the ask, settled;
	// it starts no turn, which would list the session again. Any other
	// message is refused, before anything else is said of the session.
	if s.GetUnlisted() {
		if in.GetReplyTo() != "" {
			return nil
		}
		return refuseArchived(s)
	}
	if a.agent(s.GetAgent()) == nil {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on that Node"}
	}
	m := &apppb.QueuedMessage{Text: envelope(in, a.startedBy(tx, s, in.GetFrom().GetUri())), Messages: []string{id}}
	changed, err := a.submit(tx, s, m, false)
	if admissionFull(err) && (in.Kind == apppb.MessageKind_MESSAGE_KIND_REPLY || in.Kind == apppb.MessageKind_MESSAGE_KIND_NOTICE) {
		changed, err = a.waitForSlot(tx, s, m, false)
	}
	if err != nil {
		return err
	}
	// An agent waiting for some sessions hears any other at once.
	if err := messageReceived(tx, s, in, false); err != nil {
		return err
	}
	b, err := proto.Marshal(in)
	if err != nil {
		return err
	}
	if err := tx.Put(inbox, id, b); err != nil {
		return err
	}
	return saveIf(tx, s, changed)
}

// deliverHandler serves "message.deliver": another Node of the Network
// hands this one a message from one of its sessions.
func (a *App) deliverHandler(ctx context.Context, call state.UnlockedCall) error {
	var d apppb.Deliver
	if err := proto.Unmarshal(call.Payload, &d); err != nil {
		return invalid("malformed message")
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		return a.accept(tx, call.Peer.Node, &d)
	})
}

// sendHandler serves "message.send" from a member device, under its own
// identity, outside State's write lock, as a message may go to another Node.
func (a *App) sendHandler(ctx context.Context, call state.UnlockedCall) error {
	b, err := a.deliverDevice(ctx, call.Peer, call.ID, call.Payload)
	if err != nil {
		return err
	}
	return setUnlockedResult(call, b)
}

func (a *App) deliverDevice(ctx context.Context, peer keywire.Peer, cmdID [16]byte, payload []byte) ([]byte, error) {
	var q apppb.SendSessionMessage
	if err := proto.Unmarshal(payload, &q); err != nil {
		return nil, invalid("malformed message.send")
	}
	if q.GetTo() == "" {
		return nil, invalid("recipient uri required")
	}
	if q.WaitSeconds != nil {
		return nil, invalid("wait_seconds is for sessions' agents: a device collects answers with message.wait")
	}
	if q.GetText() == "" {
		return nil, invalid("message text required")
	}
	kind := apppb.MessageKind_MESSAGE_KIND_MESSAGE
	if q.GetReply() {
		kind = apppb.MessageKind_MESSAGE_KIND_ASK
	}
	owner := deviceOwner(deviceSenderID(peer.Key))
	msgID := deviceMessageIDForCommand(peer.Key, cmdID)
	actCtx := withActor(WithoutTx(ctx), deviceActor(peer))
	var existing *apppb.Message
	if err := a.update(actCtx, func(tx state.Tx) error {
		got, ok, err := loadMessage(tx, msgID)
		if err != nil || !ok {
			return err
		}
		existing = got
		return nil
	}); err != nil {
		return nil, err
	}
	var (
		m   *apppb.Message
		err error
	)
	if existing != nil {
		if existing.GetStatus() == apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
			m, err = a.deliverOut(actCtx, existing.GetId())
		} else {
			m = existing
		}
	} else {
		m, err = a.postSession(actCtx, owner, outgoing{id: msgID, to: q.GetTo(), kind: kind, text: q.GetText()})
	}
	if err != nil {
		return nil, err
	}
	return proto.Marshal(a.describeProto(m, q.GetReply()))
}
