package app

import (
	"context"
	"errors"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	deliverCommand = "message.deliver"
	sendCommand    = "message.send"
	waitCommand    = "message.wait"
	// expireAfter is how long a message waits for its Node to be reached.
	expireAfter = 24 * time.Hour
	// retryAfter is how long until an undelivered message is tried again.
	retryAfter = 15 * time.Second
	// partyTimeout bounds asking another Node what a session is.
	partyTimeout = 10 * time.Second
)

// outgoing is a message a session of this Node is to send.
type outgoing struct {
	// id is the message's, or empty for a new one.
	id       string
	session  string
	to       string
	kind     apppb.MessageKind
	text     string
	replyTo  string
	hops     uint32
	resolved *apppb.MessageParty
	started  bool
	call     string
}

// post records o and tries to deliver it at once; it returns the record as
// it then stands. One whose Node cannot be reached stays queued.
func (a *App) post(ctx context.Context, o outgoing) (*apppb.Message, error) {
	target, err := a.parseIn(o.to, uri.KindSession)
	if err != nil {
		return nil, err
	}
	if len(o.text) > maxMessageText {
		return nil, invalid("a message says at most 64 KiB")
	}
	if o.hops > maxHops {
		return nil, &state.Rejection{Code: "too_many_hops", Message: "the chain of asks is too long"}
	}
	if o.resolved == nil {
		o.resolved = a.resolve(ctx, target)
	}
	if o.id == "" {
		o.id = uri.NewID().String()
	}
	now := time.Now()
	m := &apppb.Message{Id: o.id, Session: o.session, To: o.to, Kind: o.kind, Text: o.text, ReplyTo: o.replyTo,
		CreatedMs: now.UnixMilli(), Status: apppb.MessageStatus_MESSAGE_STATUS_QUEUED, Target: o.resolved, Hops: o.hops,
		RetryMs: now.UnixMilli(), ExpiresMs: now.Add(expireAfter).UnixMilli(), Started: o.started, Call: o.call}
	release, err := a.makeOutboxRoom(ctx, m)
	if err != nil {
		return nil, err
	}
	var existing *apppb.Message
	err = a.update(ctx, func(tx state.Tx) error {
		if got, ok, err := loadMessage(tx, m.GetId()); err != nil {
			return err
		} else if ok {
			existing = got
			return nil
		}
		return a.saveMessage(tx, m)
	})
	if err != nil {
		// Out of the outbox before the hold ends, so nothing gives it up.
		a.dequeue(m.GetId())
		if release != nil {
			release()
		}
		return nil, err
	}
	if existing != nil {
		if release != nil {
			release()
		}
		if existing.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
			a.dequeue(existing.GetId())
			return existing, nil
		}
		return a.deliverOut(ctx, existing.GetId())
	}
	a.pend(m)
	if release == nil {
		return a.deliverOut(ctx, m.GetId())
	}
	// The hold passes to the delivery, so a full outbox cannot give m up
	// between its record and its first try.
	return a.deliverHeld(ctx, m.GetId(), release)
}

// resolve says what the session at target is, as far as can be learned
// now; at least its URI.
func (a *App) resolve(ctx context.Context, target uri.URI) *apppb.MessageParty {
	p := &apppb.MessageParty{Uri: target.String()}
	if a.local(target) {
		_ = a.update(ctx, func(tx state.Tx) error {
			if got, err := a.party(tx, target.Session.String()); err == nil {
				p = got
			}
			return nil
		})
		return p
	}
	node := keywire.NodeID(target.Node)
	ctx, cancel := context.WithTimeout(ctx, partyTimeout)
	defer cancel()
	if cl, err := a.Nodes.Client(ctx, node); err == nil {
		if b, err := cl.Query(ctx, partyQuery, partyArgs(target.Session.String())); err == nil {
			got := &apppb.MessageParty{}
			if proto.Unmarshal(b, got) == nil && got.GetUri() == p.GetUri() {
				p = got
			}
		}
	}
	p.Node = a.nodeName(node)
	return p
}

// deliverOut tries once to deliver queued message id and returns its
// record as it then stands.
func (a *App) deliverOut(ctx context.Context, id string) (*apppb.Message, error) {
	a.mu.Lock()
	if _, busy := a.delivering[id]; busy {
		a.mu.Unlock()
		return a.message(ctx, id)
	}
	a.delivering[id] = struct{}{}
	a.mu.Unlock()
	return a.deliverHeld(ctx, id, func() {
		a.mu.Lock()
		delete(a.delivering, id)
		a.mu.Unlock()
	})
}

// deliverHeld is deliverOut for id already held as being tried; release
// ends the hold.
func (a *App) deliverHeld(ctx context.Context, id string, release func()) (*apppb.Message, error) {
	defer release()
	m, err := a.message(ctx, id)
	if err != nil || m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
		return m, err
	}
	target, err := a.parseIn(m.GetTo(), uri.KindSession)
	if err != nil && (m.GetKind() == apppb.MessageKind_MESSAGE_KIND_REPLY || (m.GetKind() == apppb.MessageKind_MESSAGE_KIND_NOTICE && m.GetReplyTo() != "")) {
		target, err = a.parseIn(m.GetTo(), uri.KindDevice)
	}
	if err != nil {
		return a.conclude(ctx, id, apppb.MessageStatus_MESSAGE_STATUS_FAILED, err.Error())
	}
	var d *apppb.Deliver
	if err := a.update(ctx, func(tx state.Tx) error {
		var from *apppb.MessageParty
		if devID, ok := deviceOwnerID(m.GetSession()); ok {
			from = &apppb.MessageParty{Uri: a.deviceURI(devID)}
		} else {
			var err error
			from, err = a.party(tx, m.GetSession())
			if err != nil {
				return err
			}
		}
		to := ""
		if target.Kind == uri.KindSession {
			to = target.Session.String()
		}
		d = &apppb.Deliver{Uri: a.messageURI(m.GetSession(), id), To: to, Kind: m.GetKind(), Text: m.GetText(),
			ReplyTo: m.GetReplyTo(), From: from, Hops: m.GetHops()}
		return nil
	}); err != nil {
		return a.conclude(ctx, id, apppb.MessageStatus_MESSAGE_STATUS_FAILED, err.Error())
	}
	if a.local(target) {
		err := a.update(ctx, func(tx state.Tx) error {
			_, self := a.self()
			// What accept wrote before refusing stays unwritten.
			if err := a.accept(tx, self, d); err != nil {
				return err
			}
			return a.mark(tx, id, apppb.MessageStatus_MESSAGE_STATUS_DELIVERED, "")
		})
		if err != nil {
			return a.conclude(ctx, id, refusal(err), err.Error())
		}
		a.dequeue(id)
		return a.message(ctx, id)
	}
	payload, err := proto.Marshal(d)
	if err != nil {
		return nil, err
	}
	err = a.remoteDeliver(ctx, keywire.NodeID(target.Node), id, payload)
	var rej *state.Rejection
	var fail *state.Failure
	switch {
	case err == nil:
		return a.conclude(ctx, id, apppb.MessageStatus_MESSAGE_STATUS_DELIVERED, "")
	case errors.As(err, &rej):
		return a.conclude(ctx, id, apppb.MessageStatus_MESSAGE_STATUS_REFUSED, rej.Message)
	case errors.As(err, &fail):
		return a.conclude(ctx, id, apppb.MessageStatus_MESSAGE_STATUS_FAILED, fail.Message)
	}
	// Not reached: tried again later.
	return a.message(ctx, id)
}

func (a *App) remoteDeliver(ctx context.Context, node keywire.NodeID, id string, payload []byte) error {
	if a.Nodes == nil {
		return errors.New("this Node reaches no other")
	}
	key, err := uri.ParseID(id)
	if err != nil {
		return err
	}
	cl, err := a.Nodes.Client(ctx, node)
	if err != nil {
		return err
	}
	return cl.Command(ctx, [16]byte(key), deliverCommand, payload)
}

// refusal is the status of a message accept turned down with err.
func refusal(err error) apppb.MessageStatus {
	var rej *state.Rejection
	if errors.As(err, &rej) {
		return apppb.MessageStatus_MESSAGE_STATUS_REFUSED
	}
	return apppb.MessageStatus_MESSAGE_STATUS_FAILED
}

// conclude settles queued message id at status and returns its record.
func (a *App) conclude(ctx context.Context, id string, status apppb.MessageStatus, why string) (*apppb.Message, error) {
	if err := a.update(ctx, func(tx state.Tx) error { return a.mark(tx, id, status, why) }); err != nil {
		return nil, err
	}
	a.dequeue(id)
	m, err := a.message(ctx, id)
	if err == nil && m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_DELIVERED {
		if _, isDev := deviceOwnerID(m.GetSession()); !isDev {
			a.unpend(m)
		}
	}
	return m, err
}

// mark moves message id on from queued.
func (a *App) mark(tx state.Tx, id string, status apppb.MessageStatus, why string) error {
	m, ok, err := loadMessage(tx, id)
	if err != nil || !ok || m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_QUEUED {
		return err
	}
	m.Status, m.Error, m.RetryMs = status, why, 0
	return a.saveMessage(tx, m)
}

func (a *App) message(ctx context.Context, id string) (*apppb.Message, error) {
	var m *apppb.Message
	err := a.update(ctx, func(tx state.Tx) error {
		got, ok, err := loadMessage(tx, id)
		if err == nil && !ok {
			err = &state.Rejection{Code: "not_found", Message: "no message " + id}
		}
		m = got
		return err
	})
	return m, err
}

func (a *App) dequeue(id string) {
	a.mu.Lock()
	delete(a.outbox, id)
	a.mu.Unlock()
}

// pend and unpend keep track of the asks each session has open.
func (a *App) pend(m *apppb.Message) {
	if m.GetKind() != apppb.MessageKind_MESSAGE_KIND_ASK {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pendingAsks[m.GetSession()] == nil {
		a.pendingAsks[m.GetSession()] = map[string]struct{}{}
	}
	a.pendingAsks[m.GetSession()][m.GetId()] = struct{}{}
}

func (a *App) unpend(m *apppb.Message) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.pendingAsks[m.GetSession()], m.GetId())
	if len(a.pendingAsks[m.GetSession()]) == 0 {
		delete(a.pendingAsks, m.GetSession())
	}
}
