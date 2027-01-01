package app

import (
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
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

func (a *App) nodeURI() string {
	network, node := a.self()
	return uri.URI{Kind: uri.KindNode, Network: uri.Network(network), Node: uri.ID(node)}.String()
}

func (a *App) agentURI(id string) string {
	network, node := a.self()
	return uri.URI{Kind: uri.KindAgent, Network: uri.Network(network), Node: uri.ID(node), Agent: id}.String()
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

// settingField is a session field "session.updated" tells of.
type settingField struct {
	name string
	num  protowire.Number
	get  func(*apppb.Session) string
}

// settingFields are the session fields "session.updated" tells of.
var settingFields = func() [8]settingField {
	fields := (&apppb.Session{}).ProtoReflect().Descriptor().Fields()
	out := [...]settingField{
		{name: "title", get: (*apppb.Session).GetTitle},
		{name: "permission", get: (*apppb.Session).GetPermission},
		{name: "model", get: (*apppb.Session).GetModel},
		{name: "effort", get: (*apppb.Session).GetEffort},
		{name: "provider", get: (*apppb.Session).GetProvider},
		{name: "claude_auto_memory", get: (*apppb.Session).GetClaudeAutoMemory},
		{name: "router", get: (*apppb.Session).GetRouter},
		{name: "parent", get: (*apppb.Session).GetParent},
	}
	for i := range out {
		out[i].num = fields.ByName(protoreflect.Name(out[i].name)).Number()
	}
	return out
}()

var sessionFieldNums = func() struct {
	state, quietSinceMs, unlisted, elsewhere, background, retry, compactedBefore protowire.Number
} {
	fields := (&apppb.Session{}).ProtoReflect().Descriptor().Fields()
	num := func(name protoreflect.Name) protowire.Number { return fields.ByName(name).Number() }
	return struct {
		state, quietSinceMs, unlisted, elsewhere, background, retry, compactedBefore protowire.Number
	}{
		state:           num("state"),
		quietSinceMs:    num("quiet_since_ms"),
		unlisted:        num("unlisted"),
		elsewhere:       num("elsewhere"),
		background:      num("background"),
		retry:           num("retry"),
		compactedBefore: num("compacted_before"),
	}
}()

// sessionPrev holds the tracked fields of a stored session row read in one
// wire scan without decoding the full protobuf.
type sessionPrev struct {
	settings        [len(settingFields)][]byte
	compactedBefore bool
	running         bool
	quiet           bool
	unlisted        bool
	elsewhere       bool
	retry           bool
	background      uint32
}

func sessionRunning(st apppb.SessionState) bool {
	return st == apppb.SessionState_SESSION_STATE_RUNNING || st == apppb.SessionState_SESSION_STATE_CANCELLING
}

// prevOf reads the tracked fields of a session from its wire form, decoding
// nothing else: sessions are saved often, and most saves change none of them.
func prevOf(b []byte) (sessionPrev, error) {
	var out sessionPrev
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
		switch typ {
		case protowire.BytesType:
			switch num {
			case sessionFieldNums.elsewhere:
				out.elsewhere = true
				n = protowire.ConsumeFieldValue(num, typ, b)
			case sessionFieldNums.retry:
				out.retry = true
				n = protowire.ConsumeFieldValue(num, typ, b)
			case sessionFieldNums.background:
				out.background++
				n = protowire.ConsumeFieldValue(num, typ, b)
			default:
				if i := slices.IndexFunc(settingFields[:], func(f settingField) bool { return f.num == num }); i >= 0 {
					out.settings[i], n = protowire.ConsumeBytes(b)
				} else {
					n = protowire.ConsumeFieldValue(num, typ, b)
				}
			}
		case protowire.VarintType:
			switch num {
			case sessionFieldNums.compactedBefore:
				var v uint64
				v, n = protowire.ConsumeVarint(b)
				out.compactedBefore = v != 0
			case sessionFieldNums.state:
				var v uint64
				v, n = protowire.ConsumeVarint(b)
				out.running = sessionRunning(apppb.SessionState(v))
			case sessionFieldNums.quietSinceMs:
				var v uint64
				v, n = protowire.ConsumeVarint(b)
				out.quiet = v != 0
			case sessionFieldNums.unlisted:
				var v uint64
				v, n = protowire.ConsumeVarint(b)
				out.unlisted = v != 0
			default:
				n = protowire.ConsumeFieldValue(num, typ, b)
			}
		default:
			n = protowire.ConsumeFieldValue(num, typ, b)
		}
		if n < 0 {
			return out, protowire.ParseError(n)
		}
		b = b[n:]
	}
	return out, nil
}

// sessionChanged reports what of s's settings, archival or operational status
// changed from old, its stored row.
func sessionChanged(tx state.Tx, old []byte, s *apppb.Session) error {
	was, err := prevOf(old)
	if err != nil {
		return err
	}
	var fields []string
	for i, f := range settingFields {
		if string(was.settings[i]) != f.get(s) {
			fields = append(fields, f.name)
		}
	}
	if len(fields) > 0 {
		e := sessionEvent(s)
		e.Payload = &apppb.Event_SessionUpdated{SessionUpdated: &apppb.SessionUpdated{Fields: fields, Parent: s.Parent, Title: truncate(s.GetTitle(), maxEventText)}}
		if _, err := emit(tx, e); err != nil {
			return err
		}
	}
	if was.unlisted && !s.GetUnlisted() {
		e := sessionEvent(s)
		e.Payload = &apppb.Event_SessionUnarchived{SessionUnarchived: &apppb.SessionUnarchived{}}
		if _, err := emit(tx, e); err != nil {
			return err
		}
	}
	running := sessionRunning(s.GetState())
	quiet := s.GetQuietSinceMs() != 0
	retry := s.GetRetry() != nil
	elsewhere := s.GetElsewhere() != nil
	background := uint32(len(s.GetBackground()))
	var changed []string
	if was.compactedBefore != s.CompactedBefore {
		changed = append(changed, "compactedBefore")
	}
	if was.running != running {
		changed = append(changed, "running")
	}
	if was.quiet != quiet {
		changed = append(changed, "quiet")
	}
	if was.retry != retry {
		changed = append(changed, "retry")
	}
	if was.elsewhere != elsewhere {
		changed = append(changed, "elsewhere")
	}
	if was.background != background {
		changed = append(changed, "background")
	}
	q, err := loadQueue(tx, s.Id)
	if err != nil {
		return err
	}
	return q.publishStatus(s, changed)
}

func sessionRewound(tx state.Tx, s *apppb.Session, turn string) error {
	e := sessionEvent(s)
	e.Payload = &apppb.Event_SessionRewound{SessionRewound: &apppb.SessionRewound{Turn: turn, Rewinds: s.GetRewinds()}}
	_, err := emit(tx, e)
	return err
}

func (a *App) sessionCompacted(tx state.Tx, s *apppb.Session, t *turn) error {
	r := t.record
	e := sessionEvent(s)
	e.Cause = a.eventURI(r.GetStartedEvent())
	e.Payload = &apppb.Event_SessionCompacted{SessionCompacted: &apppb.SessionCompacted{
		Turn: r.GetId(), BeforeTokens: r.BeforeTokens,
		DurationMs: max(0, r.GetEndedMs()-r.GetStartedMs()), Reattached: t.reattach,
	}}
	_, err := emit(tx, e)
	return err
}

// turnStarted reports turn r of s, and marks r with its event. Its cause
// is the first message it carries.
func (a *App) turnStarted(tx state.Tx, s *apppb.Session, r *apppb.Turn) error {
	e := sessionEvent(s)
	s.CompactedBefore = s.LastCompacted
	s.LastCompacted = false
	started := &apppb.TurnStarted{Turn: r.GetId(), Woken: r.GetWoken(), StartReason: r.GetStartReason(), DecisionId: r.DecisionId, Priority: r.Priority, TriggerSource: sourceName(r.TriggerSource)}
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
	ended := &apppb.TurnEnded{Turn: r.GetId(), StartReason: r.GetStartReason(), DecisionId: r.DecisionId, Priority: r.Priority, TriggerSource: sourceName(r.TriggerSource), Outcome: turnEnd(o.GetStatus()), Error: truncate(o.GetError(), maxEventText),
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

func requestOpened(tx state.Tx, s *apppb.Session, r *apppb.Request, autoApproved bool) error {
	opened := &apppb.RequestOpened{Request: r.GetId(), AutoApproved: autoApproved}
	switch k := r.GetKind().(type) {
	case *apppb.Request_Permission:
		opened.Kind, opened.Title = apppb.RequestKind_REQUEST_KIND_PERMISSION, truncate(k.Permission.GetTitle(), maxTitle)
	case *apppb.Request_Questions:
		opened.Kind = apppb.RequestKind_REQUEST_KIND_QUESTIONS
	case *apppb.Request_Start:
		opened.Kind = apppb.RequestKind_REQUEST_KIND_START
	case *apppb.Request_Secret:
		opened.Kind, opened.Title = apppb.RequestKind_REQUEST_KIND_SECRET, truncate(k.Secret.GetLabel(), maxTitle)
	}
	e := sessionEvent(s)
	e.Payload = &apppb.Event_RequestOpened{RequestOpened: opened}
	_, err := emit(tx, e)
	return err
}

func requestClosed(tx state.Tx, s *apppb.Session, r *apppb.Request, outcome apppb.RequestOutcome, autoApproved bool) error {
	var e *apppb.Event
	if s != nil {
		e = sessionEvent(s)
	} else {
		e = &apppb.Event{Session: r.GetSessionId()}
	}
	e.Payload = &apppb.Event_RequestClosed{RequestClosed: &apppb.RequestClosed{Request: r.GetId(), Outcome: outcome, AutoApproved: autoApproved}}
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

// messageSettled reports outgoing message m reaching its outcome.
func (a *App) messageSettled(tx state.Tx, m *apppb.Message) error {
	var e *apppb.Event
	if _, isDev := deviceOwnerID(m.GetSession()); isDev {
		e = &apppb.Event{}
	} else {
		s, err := loadSession(tx, m.GetSession())
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		e = sessionEvent(s)
	}
	e.Payload = &apppb.Event_MessageSettled{MessageSettled: &apppb.MessageSettled{
		Message: a.messageURI(m.GetSession(), m.GetId()), Status: m.GetStatus(), Kind: m.GetKind()}}
	_, err := emit(tx, e)
	return err
}

// messageDone says whether m has reached its final status for its kind:
// an ask waits past DELIVERED for a reply; other messages settle on DELIVERED.
func messageDone(m *apppb.Message) bool {
	switch m.GetStatus() {
	case apppb.MessageStatus_MESSAGE_STATUS_REPLIED,
		apppb.MessageStatus_MESSAGE_STATUS_FAILED,
		apppb.MessageStatus_MESSAGE_STATUS_REFUSED:
		return true
	case apppb.MessageStatus_MESSAGE_STATUS_DELIVERED:
		return m.GetKind() != apppb.MessageKind_MESSAGE_KIND_ASK
	}
	return false
}

// settledNow says whether m moves from unsettled to settled, from was.
func settledNow(was, m *apppb.Message) bool {
	return messageDone(m) && (was == nil || !messageDone(was))
}

func (a *App) pairingRequested(tx state.Tx, id string, node bool) error {
	_, err := emit(tx, &apppb.Event{
		Subject: a.nodeURI(),
		Payload: &apppb.Event_PairingRequested{PairingRequested: &apppb.PairingRequested{Id: id, Node: node}},
	})
	return err
}

func (a *App) pairingAnswered(tx state.Tx, id string, allow bool, actor *apppb.EventActor) error {
	_, err := emit(tx, &apppb.Event{
		Subject: a.nodeURI(),
		Actor:   actor,
		Payload: &apppb.Event_PairingAnswered{PairingAnswered: &apppb.PairingAnswered{Id: id, Allow: allow}},
	})
	return err
}

func (a *App) deviceRevoked(tx state.Tx, key string, actor *apppb.EventActor) error {
	_, err := emit(tx, &apppb.Event{
		Subject: a.nodeURI(),
		Actor:   actor,
		Payload: &apppb.Event_DeviceRevoked{DeviceRevoked: &apppb.DeviceRevoked{Device: key}},
	})
	return err
}

func (a *App) deviceRenamed(tx state.Tx, key string, actor *apppb.EventActor) error {
	_, err := emit(tx, &apppb.Event{
		Subject: a.nodeURI(),
		Actor:   actor,
		Payload: &apppb.Event_DeviceRenamed{DeviceRenamed: &apppb.DeviceRenamed{Device: key}},
	})
	return err
}

func (a *App) agentOperationFinished(tx state.Tx, op *apppb.AgentOperation) error {
	_, err := emit(tx, &apppb.Event{
		Subject: a.agentURI(op.GetAgent()),
		Payload: &apppb.Event_AgentUpdated{AgentUpdated: &apppb.AgentUpdated{
			Agent: op.GetAgent(), Kind: apppb.AgentUpdateKind_AGENT_UPDATE_KIND_OPERATION,
			Operation: op.GetId(), Phase: op.GetPhase(),
		}},
	})
	return err
}

func (a *App) agentVersionAvailable(tx state.Tx, agent, version string) error {
	_, err := emit(tx, &apppb.Event{
		Subject: a.agentURI(agent),
		Payload: &apppb.Event_AgentUpdated{AgentUpdated: &apppb.AgentUpdated{
			Agent: agent, Kind: apppb.AgentUpdateKind_AGENT_UPDATE_KIND_VERSION, Version: version,
		}},
	})
	return err
}

func (a *App) agentSignInChanged(tx state.Tx, agent string, st apppb.AgentState) error {
	_, err := emit(tx, &apppb.Event{
		Subject: a.agentURI(agent),
		Payload: &apppb.Event_AgentUpdated{AgentUpdated: &apppb.AgentUpdated{
			Agent: agent, Kind: apppb.AgentUpdateKind_AGENT_UPDATE_KIND_SIGN_IN, State: st,
		}},
	})
	return err
}

func (a *App) nodeUpdateAvailable(tx state.Tx, version string) error {
	_, err := emit(tx, &apppb.Event{
		Subject: a.nodeURI(),
		Payload: &apppb.Event_NodeUpdated{NodeUpdated: &apppb.NodeUpdated{
			Kind: apppb.NodeUpdateKind_NODE_UPDATE_KIND_UPDATE_AVAILABLE, Version: version,
		}},
	})
	return err
}
