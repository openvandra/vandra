package app

import (
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
)

// maxEventText bounds an error or title an event carries.
const maxEventText = 1 << 10

// eventURI names event seq of this Node's log.
func (a *App) eventURI(seq uint64) string {
	if seq == 0 {
		return ""
	}
	network, node := a.self()
	return uri.URI{Kind: uri.KindEvent, Network: uri.Network(network), Node: uri.ID(node), Event: seq}.String()
}

func (a *App) sessionCreated(tx state.Tx, s *apppb.Session) error {
	e := sessionEvent(s)
	e.Payload = &apppb.Event_SessionCreated{SessionCreated: &apppb.SessionCreated{
		Agent: s.GetAgent(), Title: truncate(s.GetTitle(), maxEventText), Parent: s.GetParent()}}
	_, err := emit(tx, e)
	return err
}

func sessionArchived(tx state.Tx, s *apppb.Session) error {
	e := sessionEvent(s)
	e.Payload = &apppb.Event_SessionArchived{SessionArchived: &apppb.SessionArchived{}}
	_, err := emit(tx, e)
	return err
}

// sessionUpdated reports what of s's title and settings changed from was.
func sessionUpdated(tx state.Tx, was, s *apppb.Session) error {
	var fields []string
	for _, f := range []struct {
		name     string
		old, now string
	}{
		{"title", was.GetTitle(), s.GetTitle()},
		{"permission", was.GetPermission(), s.GetPermission()},
		{"model", was.GetModel(), s.GetModel()},
		{"effort", was.GetEffort(), s.GetEffort()},
		{"provider", was.GetProvider(), s.GetProvider()},
		{"router", was.GetRouter(), s.GetRouter()},
	} {
		if f.old != f.now {
			fields = append(fields, f.name)
		}
	}
	if len(fields) == 0 {
		return nil
	}
	e := sessionEvent(s)
	e.Payload = &apppb.Event_SessionUpdated{SessionUpdated: &apppb.SessionUpdated{Fields: fields, Title: truncate(s.GetTitle(), maxEventText)}}
	_, err := emit(tx, e)
	return err
}

// turnStarted reports turn r of s, and marks r with its event. Its cause
// is the first message it carries.
func (a *App) turnStarted(tx state.Tx, s *apppb.Session, r *apppb.Turn) error {
	e := sessionEvent(s)
	started := &apppb.TurnStarted{Turn: r.GetId(), Woken: r.GetWoken()}
	for _, id := range r.GetMessages() {
		in, ok, err := loadInbound(tx, id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		started.Messages = append(started.Messages, in.GetUri())
		if e.Cause == "" {
			e.Cause = a.eventURI(in.GetEvent())
		}
	}
	e.Payload = &apppb.Event_TurnStarted{TurnStarted: started}
	seq, err := emit(tx, e)
	r.StartedEvent = seq
	return err
}

// turnEnded reports the end of turn r of s, s as it is left: running on
// if its queue starts another.
func (a *App) turnEnded(tx state.Tx, s *apppb.Session, r *apppb.Turn) error {
	o := r.GetOutcome()
	ended := &apppb.TurnEnded{Turn: r.GetId(), Outcome: turnEnd(o.GetStatus()), Error: truncate(o.GetError(), maxEventText),
		Code: o.GetCode(), Usage: r.GetUsage(), Continues: s.GetState() == apppb.SessionState_SESSION_STATE_RUNNING}
	if o.GetContinued() {
		ended.RetryAtMs = s.GetRetry().GetAtMs()
	}
	if o.GetStatus() == apppb.TurnStatus_TURN_STATUS_FAILED && o.GetCode() == limitReached {
		ended.Outcome, ended.ResetsAtMs = apppb.TurnEnd_TURN_END_LIMIT_REACHED, o.GetLimitResetMs()
	}
	e := sessionEvent(s)
	e.Cause = a.eventURI(r.GetStartedEvent())
	e.Payload = &apppb.Event_TurnEnded{TurnEnded: ended}
	_, err := emit(tx, e)
	return err
}

func turnEnd(s apppb.TurnStatus) apppb.TurnEnd {
	switch s {
	case apppb.TurnStatus_TURN_STATUS_COMPLETED:
		return apppb.TurnEnd_TURN_END_COMPLETED
	case apppb.TurnStatus_TURN_STATUS_CANCELLED:
		return apppb.TurnEnd_TURN_END_CANCELLED
	case apppb.TurnStatus_TURN_STATUS_INTERRUPTED:
		return apppb.TurnEnd_TURN_END_INTERRUPTED
	}
	return apppb.TurnEnd_TURN_END_FAILED
}

func requestOpened(tx state.Tx, s *apppb.Session, r *apppb.Request) error {
	opened := &apppb.RequestOpened{Request: r.GetId()}
	switch k := r.GetKind().(type) {
	case *apppb.Request_Permission:
		opened.Kind, opened.Title = apppb.RequestKind_REQUEST_KIND_PERMISSION, truncate(k.Permission.GetTitle(), maxTitle)
	case *apppb.Request_Questions:
		opened.Kind = apppb.RequestKind_REQUEST_KIND_QUESTIONS
	case *apppb.Request_Start:
		opened.Kind = apppb.RequestKind_REQUEST_KIND_START
	}
	e := sessionEvent(s)
	e.Payload = &apppb.Event_RequestOpened{RequestOpened: opened}
	_, err := emit(tx, e)
	return err
}

func requestAnswered(tx state.Tx, s *apppb.Session, r *apppb.Request) error {
	e := sessionEvent(s)
	e.Payload = &apppb.Event_RequestAnswered{RequestAnswered: &apppb.RequestAnswered{Request: r.GetId()}}
	_, err := emit(tx, e)
	return err
}

// messageReceived reports in, given to s, and marks it with its event.
// One from another session acts for that session.
func messageReceived(tx state.Tx, s *apppb.Session, in *apppb.Inbound, steered bool) error {
	e := sessionEvent(s)
	from := in.GetFrom().GetUri()
	if from != "" {
		e.Actor = sessionEventActor(from)
	}
	e.Payload = &apppb.Event_MessageReceived{MessageReceived: &apppb.MessageReceived{
		Message: in.GetUri(), Kind: in.GetKind(), From: from, Steered: steered}}
	seq, err := emit(tx, e)
	in.Event = seq
	return err
}

// userMessage reports a message s's user sent it.
func userMessage(tx state.Tx, s *apppb.Session, steered bool) error {
	e := sessionEvent(s)
	e.Payload = &apppb.Event_MessageReceived{MessageReceived: &apppb.MessageReceived{
		Kind: apppb.MessageKind_MESSAGE_KIND_MESSAGE, Steered: steered}}
	_, err := emit(tx, e)
	return err
}

// askSettled reports ask m, which was waiting, settled now.
func (a *App) askSettled(tx state.Tx, m *apppb.Message) error {
	s, err := loadSession(tx, m.GetSession())
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	e := sessionEvent(s)
	e.Payload = &apppb.Event_MessageReplied{MessageReplied: &apppb.MessageReplied{
		Message: a.messageURI(m.GetSession(), m.GetId()), Status: m.GetStatus()}}
	_, err = emit(tx, e)
	return err
}

// settledNow says whether ask m moves from waiting to settled, from was.
func settledNow(was, m *apppb.Message) bool {
	return m.GetKind() == apppb.MessageKind_MESSAGE_KIND_ASK && !waiting(m.GetStatus()) &&
		(was == nil || waiting(was.GetStatus()))
}
