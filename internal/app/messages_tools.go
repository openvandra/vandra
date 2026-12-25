package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"golang.org/x/time/rate"
	"google.golang.org/protobuf/proto"
)

const (
	// askWait is how long ask waits for the reply unless told otherwise,
	// and maxWait the longest any tool waits.
	askWait = 120 * time.Second
	maxWait = time.Hour
	// A session sends sendBurst messages at once, then one every
	// sendEvery: a loop of sessions messaging each other slows down,
	// waiting its turn rather than failing.
	sendBurst = 30
	sendEvery = 2 * time.Second
)

// offerMessaging gives every session the tools to reach the others.
func (a *App) offerMessaging() {
	a.offer("session_list", a.sessionsTool)
	a.offer("session_read", a.readTool)
	a.offer("session_follow", a.followTool)
	a.offer("message_send", a.sendTool)
	a.offer("message_wait", a.waitTool)
	a.offerAsking("session_create", a.startTool)
	a.offerAsking("session_update", a.updateTool)
	a.offerAsking("turn_cancel", a.stopTool)
	a.offerAsking("session_archive", a.archiveTool)
	a.offerAsking("session_unarchive", a.unarchiveTool)
}

// sent is what session_send and session_wait say of a message.
type sent struct {
	Message string `json:"message"`
	Status  string `json:"status"`
	Target  *party `json:"target,omitempty"`
	Reply   string `json:"reply,omitempty"`
	Error   string `json:"error,omitempty"`
}

type party struct {
	URI     string `json:"uri"`
	Title   string `json:"title,omitempty"`
	Project string `json:"project,omitempty"`
	Agent   string `json:"agent,omitempty"`
	Node    string `json:"node,omitempty"`
}

type sendArgs struct {
	To, Text    string
	Reply       bool
	WaitSeconds *float64 `json:"wait_seconds"`
	// started marks an ask to a session started for it, as session_start
	// sends.
	started  bool
	reserved string
}

func (a *App) sendTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.SendSessionMessage
	if err := toolRequest("message_send", args, &q); err != nil {
		return "", err
	}
	in := sendArgs{To: q.GetTo(), Text: q.GetText(), Reply: q.GetReply(), WaitSeconds: q.WaitSeconds}
	if in.Reply {
		return a.ask(ctx, session, in)
	}
	if in.WaitSeconds != nil {
		return "", errors.New("wait_seconds is only for a message sent with reply")
	}
	m, err := a.postFrom(ctx, session, outgoing{to: in.To, kind: apppb.MessageKind_MESSAGE_KIND_MESSAGE, text: in.Text})
	if err != nil {
		return "", err
	}
	return result(a.describe(m, false))
}

// ask sends in asking for a reply, and waits for it as in says.
func (a *App) ask(ctx context.Context, session string, in sendArgs) (string, error) {
	wait := askWait
	if in.WaitSeconds != nil {
		wait = seconds(*in.WaitSeconds)
	}
	id := uri.NewID().String()
	w := &waiter{session: session, asks: map[string]string{id: in.To}}
	if !a.startWait(w) {
		if in.reserved != "" {
			a.slots.posted(in.reserved)
		}
		return "", refused("cycle", "the session asked is waiting for this one")
	}
	defer a.endWait(w)
	m, err := a.postFrom(ctx, session, outgoing{id: id, to: in.To, kind: apppb.MessageKind_MESSAGE_KIND_ASK, text: in.Text, started: in.started, call: CallOf(ctx)})
	if in.reserved != "" {
		a.slots.posted(in.reserved)
	}
	if err != nil {
		return "", err
	}
	if m.GetStatus() != apppb.MessageStatus_MESSAGE_STATUS_DELIVERED {
		// Refused, failed or queued for a Node out of reach: nothing to
		// wait for now.
		return result(a.describe(m, true))
	}
	got, err := a.await(ctx, w, wait)
	if err != nil {
		return "", err
	}
	return result(a.describe(got[0], true))
}

func (a *App) waitTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var in apppb.WaitMessages
	if err := toolRequest("message_wait", args, &in); err != nil {
		return "", err
	}
	asks, err := a.openAsks(ctx, session, in.GetMessages())
	if err != nil {
		return "", err
	}
	if len(asks) == 0 {
		return result([]sent{})
	}
	w := &waiter{session: session, asks: asks}
	if !a.startWait(w) {
		return "", refused("cycle", "a session asked is waiting for this one")
	}
	defer a.endWait(w)
	got, err := a.await(ctx, w, seconds(in.GetTimeoutSeconds()))
	if err != nil {
		return "", err
	}
	out := make([]sent, len(got))
	for i, m := range got {
		out[i] = a.describe(m, true)
	}
	return result(out)
}

// await waits until an ask w waits for is settled, its session is told
// something, or wait passes, and returns where each then stands. Replies
// it returns are taken: they do not reach the session again. It reads
// them again at each event of its session in the Node's event log, as any
// client follows it: its asks settling, messages coming to it.
func (a *App) await(ctx context.Context, w *waiter, wait time.Duration) ([]*apppb.Message, error) {
	got, done, at, err := a.settled(ctx, w)
	if err != nil || done {
		return got, err
	}
	timed, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	// From the head read with the asks, so no event after that read goes
	// unseen.
	sub, err := a.srv.SubscribeFeed(timed, eventsFeed, &at)
	if err == nil {
		defer func() { _ = sub.Close() }()
	}
	for {
		var b state.FeedBatch
		if err == nil {
			b, err = sub.Next(timed)
		}
		switch {
		case err == nil:
			if !concerns(b, w.session) {
				continue
			}
			got, done, _, err := a.settled(ctx, w)
			if err != nil || done {
				return got, err
			}
		case ctx.Err() != nil:
			a.endWait(w)
			if err := a.returnTaken(context.WithoutCancel(ctx), w); err != nil {
				return nil, err
			}
			return nil, context.Cause(ctx)
		case timed.Err() != nil:
			a.endWait(w)
			got, _, _, err := a.settled(ctx, w)
			return got, err
		default:
			return nil, err
		}
	}
}

// concerns says whether b may hold news of session: an event of it, or a
// reset or loss that leaves that unknown.
func concerns(b state.FeedBatch, session string) bool {
	if b.Reset || b.Missed > 0 {
		return true
	}
	for _, entry := range b.Entries {
		e, err := eventOf(entry)
		if err != nil || e.GetSession() == session {
			return true
		}
	}
	return false
}

// settled reads the asks w waits for, taking their replies, and says
// whether any is settled, or something said to its session waits in its
// queue, to hear before waiting on; and the event log's head as it read
// them.
func (a *App) settled(ctx context.Context, w *waiter) ([]*apppb.Message, bool, state.FeedCursor, error) {
	var got []*apppb.Message
	var at state.FeedCursor
	done := false
	var unpend []*apppb.Message
	err := a.update(ctx, func(tx state.Tx) error {
		got = got[:0]
		unpend = unpend[:0]
		var err error
		if at, err = tx.FeedHead(eventsFeed); err != nil {
			return err
		}
		_, isDev := deviceOwnerID(w.session)
		if !isDev {
			q, err := loadQueue(tx, w.session)
			if err != nil {
				return err
			}
			done = len(q.index.GetOrder()) > 0
		}
		for id := range w.asks {
			m, ok, err := loadMessage(tx, id)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			switch m.GetStatus() {
			case apppb.MessageStatus_MESSAGE_STATUS_REPLIED:
				done = true
				if !m.GetTaken() {
					m.Taken = true
					if err := a.saveMessage(tx, m); err != nil {
						return err
					}
				}
				if isDev {
					unpend = append(unpend, m)
				}
			case apppb.MessageStatus_MESSAGE_STATUS_FAILED, apppb.MessageStatus_MESSAGE_STATUS_REFUSED:
				done = true
				if isDev {
					if !m.GetTaken() {
						m.Taken = true
						if err := a.saveMessage(tx, m); err != nil {
							return err
						}
					}
					unpend = append(unpend, m)
				}
			}
			got = append(got, m)
		}
		return nil
	})
	if err == nil {
		for _, m := range unpend {
			a.unpend(m)
		}
	}
	return got, done, at, err
}

// returnTaken sends on to their sessions the replies taken for w, which
// ended before handing them to its agent.
func (a *App) returnTaken(ctx context.Context, w *waiter) error {
	var result error
	for id := range w.asks {
		err := a.releaseTaken(ctx, id, true)
		if err != nil {
			// A rejected handoff rolls back the transaction, including Taken.
			// Keep the settled result available even when it cannot start a turn.
			result = errors.Join(result, err, a.releaseTaken(ctx, id, false))
		}
	}
	return result
}

func (a *App) releaseTaken(ctx context.Context, id string, deliver bool) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		m, ok, err := loadMessage(tx, id)
		if err != nil || !ok || !m.Taken || m.Status != apppb.MessageStatus_MESSAGE_STATUS_REPLIED {
			return err
		}
		m.Taken = false
		if err := a.saveMessage(tx, m); err != nil || !deliver {
			return err
		}
		reply, err := uri.Parse(m.ReplyUri)
		if err != nil {
			return err
		}
		in := &apppb.Inbound{Uri: m.ReplyUri, Kind: apppb.MessageKind_MESSAGE_KIND_REPLY, Text: m.Reply,
			ReplyTo: a.messageURI(m.Session, m.Id), Session: m.Session, From: m.Target, ReceivedMs: time.Now().UnixMilli()}
		return a.hand(tx, reply.Message.String(), in)
	})
}

// postSession posts o for session or device owner, returning a *state.Rejection when refused.
func (a *App) postSession(ctx context.Context, session string, o outgoing) (*apppb.Message, error) {
	if _, isDev := deviceOwnerID(session); !isDev && o.to == a.sessionURI(session) {
		return nil, &state.Rejection{Code: "self", Message: "a session cannot message itself"}
	}
	if err := a.paceSend(ctx, session); err != nil {
		return nil, err
	}
	o.session = session
	hops, err := a.hopsOf(ctx, session)
	if err != nil {
		return nil, err
	}
	o.hops = hops + 1
	return a.post(ctx, o)
}

// postWait bounds posting a message from a tool: a Node whose writes are
// held, or one that takes a message and never answers, must not hold the
// call. errPostWait ends a post that took longer.
var (
	postWait    = 30 * time.Second
	errPostWait = errors.New("message not posted in time")
)

// postFrom posts o for session, within the bounds its sending keeps to,
// giving up after postWait: the post then goes on, and may still send it.
func (a *App) postFrom(ctx context.Context, session string, o outgoing) (*apppb.Message, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, postWait, errPostWait)
	defer cancel()
	type posted struct {
		m   *apppb.Message
		err error
	}
	done := make(chan posted, 1)
	go func() {
		m, err := a.postWithin(ctx, session, o)
		done <- posted{m, err}
	}()
	select {
	case p := <-done:
		return p.m, p.err
	case <-ctx.Done():
	}
	select {
	case p := <-done:
		return p.m, p.err
	default:
	}
	if errors.Is(context.Cause(ctx), errPostWait) {
		return nil, fmt.Errorf("the message was not posted within %s, as the Node is busy; it may still be sent", postWait)
	}
	return nil, ctx.Err()
}

// postWithin posts o for session as postFrom does, refusals told to the
// tool.
func (a *App) postWithin(ctx context.Context, session string, o outgoing) (*apppb.Message, error) {
	m, err := a.postSession(ctx, session, o)
	var rej *state.Rejection
	if errors.As(err, &rej) {
		return nil, refused(rej.Code, rej.Message)
	}
	return m, err
}

// hopsOf is how far along a chain of asks session's running turn is: the
// most hops among the messages it carries.
func (a *App) hopsOf(ctx context.Context, session string) (uint32, error) {
	a.mu.Lock()
	t := a.active[session]
	a.mu.Unlock()
	if t == nil {
		return 0, nil
	}
	var hops uint32
	err := a.update(ctx, func(tx state.Tx) error {
		for _, id := range t.record.GetMessages() {
			in, ok, err := loadInbound(tx, id)
			if err != nil {
				return err
			}
			if ok {
				hops = max(hops, in.GetHops())
			}
		}
		return nil
	})
	return hops, err
}

// paceSend waits until session may send again. A session whose pace has
// recovered in full is forgotten.
func (a *App) paceSend(ctx context.Context, session string) error {
	now := time.Now()
	a.mu.Lock()
	for id, l := range a.sends {
		if id != session && l.TokensAt(now) >= sendBurst {
			delete(a.sends, id)
		}
	}
	l := a.sends[session]
	if l == nil {
		l = rate.NewLimiter(rate.Every(sendEvery), sendBurst)
		a.sends[session] = l
	}
	a.mu.Unlock()
	// Wait fails at once when the turn falls past ctx's deadline, such as
	// postWait's; say so rather than leave rate's own words.
	if err := l.Wait(ctx); err != nil {
		if ctx.Err() != nil {
			return err
		}
		return fmt.Errorf("this session is sending faster than one message every %s; its turn comes after this call's deadline", sendEvery)
	}
	return nil
}

// openAsks are the asks of session named in ids, or all it has open.
func (a *App) openAsks(ctx context.Context, session string, ids []string) (map[string]string, error) {
	out := map[string]string{}
	err := a.update(ctx, func(tx state.Tx) error {
		if len(ids) == 0 {
			a.mu.Lock()
			for id := range a.pendingAsks[session] {
				ids = append(ids, id)
			}
			a.mu.Unlock()
		}
		for _, u := range ids {
			id := u
			if p, err := uri.Parse(u); err == nil && p.Kind == uri.KindMessage {
				id = p.Message.String()
			}
			m, ok, err := loadMessage(tx, id)
			if err != nil {
				return err
			}
			if ok && m.GetSession() == session && m.GetKind() == apppb.MessageKind_MESSAGE_KIND_ASK {
				out[id] = m.GetTo()
			}
		}
		return nil
	})
	return out, err
}

func (a *App) describeProto(m *apppb.Message, asked bool) *apppb.MessageResult {
	s := a.describe(m, asked)
	out := &apppb.MessageResult{
		Message: s.Message,
		Status:  s.Status,
		Reply:   s.Reply,
		Error:   s.Error,
	}
	if t := m.GetTarget(); t != nil {
		out.Target = proto.CloneOf(t)
	}
	return out
}

// messageWaiter serves command "message.wait": checks the calling device's
// open asks (or the named ones), takes any settled replies atomically in the
// command's transaction, and returns where each stands.
type messageWaiter struct{ a *App }

func (h messageWaiter) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.WaitMessages
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed message.wait")
	}
	if q.GetTimeoutSeconds() != 0 {
		return nil, invalid("timeout_seconds is for sessions' agents: a device is answered at once")
	}
	owner := deviceOwner(deviceSenderID(peer.Key))
	asks, err := h.a.openAsks(ctx, owner, q.GetMessages())
	if err != nil {
		return nil, err
	}
	if len(asks) == 0 {
		return proto.Marshal(&apppb.WaitedMessages{})
	}
	got, _, _, err := h.a.settled(ctx, &waiter{session: owner, asks: asks})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(got, func(x, y *apppb.Message) int { return cmp.Compare(x.GetId(), y.GetId()) })
	res := &apppb.WaitedMessages{Results: make([]*apppb.MessageResult, len(got))}
	for i, m := range got {
		res.Results[i] = h.a.describeProto(m, true)
	}
	return proto.Marshal(res)
}

func (a *App) describe(m *apppb.Message, asked bool) sent {
	s := sent{Message: a.messageURI(m.GetSession(), m.GetId()), Error: m.GetError()}
	switch m.GetStatus() {
	case apppb.MessageStatus_MESSAGE_STATUS_QUEUED:
		s.Status = "queued"
	case apppb.MessageStatus_MESSAGE_STATUS_DELIVERED:
		s.Status = "delivered"
		if asked {
			s.Status = "working"
		}
	case apppb.MessageStatus_MESSAGE_STATUS_REPLIED:
		s.Status, s.Reply = "replied", m.GetReply()
	case apppb.MessageStatus_MESSAGE_STATUS_FAILED:
		s.Status = "failed"
	case apppb.MessageStatus_MESSAGE_STATUS_REFUSED:
		s.Status = "refused"
	}
	if t := m.GetTarget(); t != nil {
		s.Target = &party{URI: t.GetUri(), Title: t.GetTitle(), Project: t.GetProject(), Agent: t.GetAgent(), Node: t.GetNode()}
	}
	return s
}

// refused is a tool's call turned down for why. One with wrong arguments
// may be made again with right ones; any other only once the user asks
// for it again, as when the user declined it and then changes their mind.
func refused(code, why string) error {
	if code == "invalid" {
		return errors.New("invalid: " + why)
	}
	return fmt.Errorf("refused (%s): %s; do not retry it unless your user asks for it again", code, why)
}

func seconds(s float64) time.Duration {
	d := time.Duration(s * float64(time.Second))
	return min(max(d, 0), maxWait)
}

func result(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

// startToolDescription describes session_start with the agents registered
// now, each with its permission levels: a model told only that there are
// some guesses their ids.
// startToolAgents ends session_create's description with this machine's
// agents, as registered now, and their permission levels.
func (a *App) startToolAgents() string {
	var agents []string
	acp := a.antigravityACP.Load()
	for _, o := range a.offeredNow() {
		if antigravityOff(o.ID, acp) {
			continue
		}
		agents = append(agents, o.ID+" (permission "+levelIDs(o.Agent)+")")
	}
	return "\nThis machine's agents: " + strings.Join(agents, ", ") + "."
}
