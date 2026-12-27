package app

import (
	"context"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/idlecompact"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const compactPolicies = "compact-policy"

func promotion(tx state.Tx, s *apppb.Session) (bool, error) {
	switch s.GetCompactPriority() {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	p, err := nodePolicy(tx)
	return p.GetEnabled(), err
}

func storedPolicy(tx state.Tx) (*apppb.CompactPolicy, error) {
	b, ok, err := tx.Get(compactPolicies, "default")
	if err != nil {
		return nil, err
	}
	var p apppb.CompactPolicy
	if ok {
		if err := proto.Unmarshal(b, &p); err != nil {
			return nil, err
		}
	}
	return &p, nil
}

func nodePolicy(tx state.Tx) (*apppb.CompactPolicy, error) {
	p, err := storedPolicy(tx)
	if err != nil {
		return nil, err
	}
	if p.Enabled == nil {
		p.Enabled = proto.Bool(true)
	}
	if p.CompactThreshold == nil {
		p.CompactThreshold = proto.Int32(idlecompact.Default)
	}
	return p, nil
}

func validateThreshold(n int32) error {
	if n < 0 || n > 1_000_000 {
		return invalid("compactThreshold must be 0 to 1000000 tokens")
	}
	return nil
}

func threshold(tx state.Tx, s *apppb.Session) (int32, error) {
	if s.CompactThreshold != nil {
		return s.GetCompactThreshold(), nil
	}
	p, err := nodePolicy(tx)
	return p.GetCompactThreshold(), err
}

func (a *App) compactPolicyCmd(ctx context.Context, c state.Call) error {
	if !device(c.Peer) {
		t, ok := tokenFrom(ctx, c.Peer)
		if !ok || t.GetLevel() < apppb.TokenLevel_TOKEN_LEVEL_MANAGE || !a.wholeNode(t.GetScope()) {
			return forbidden()
		}
	}
	var p apppb.CompactPolicy
	if proto.Unmarshal(c.Payload, &p) != nil {
		return invalid("malformed policy")
	}
	current, err := storedPolicy(c.Tx)
	if err != nil {
		return err
	}
	if p.Enabled != nil || p.CompactThreshold != nil {
		if p.CompactThreshold != nil {
			if err := validateThreshold(p.GetCompactThreshold()); err != nil {
				return err
			}
			current.CompactThreshold = p.CompactThreshold
		}
		if p.Enabled != nil {
			current.Enabled = p.Enabled
		}
		if err := saveCompactPolicy(c.Tx, current); err != nil {
			return err
		}
	}
	effective, err := nodePolicy(c.Tx)
	if err != nil {
		return err
	}
	return setCallResult(c, mustMarshal(effective))
}

func (a *App) wholeNode(scope *apppb.TokenScope) bool {
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Network:
		return true
	case *apppb.TokenScope_Node:
		return k.Node.GetNode() == a.selfID()
	}
	return false
}

func (a *App) readCompactPolicy(_ context.Context, c state.Call) error {
	var m apppb.GetCompactPolicy
	if proto.Unmarshal(c.Payload, &m) != nil {
		return invalid("malformed request")
	}
	s, err := loadSession(c.Tx, m.GetSessionId())
	if err != nil {
		return err
	}
	q, err := loadQueue(c.Tx, s.GetId())
	if err != nil {
		return err
	}
	status, err := q.compactStatus(s)
	if err != nil {
		return err
	}
	n, err := threshold(c.Tx, s)
	if err != nil {
		return err
	}
	status.SessionThreshold = s.CompactThreshold
	status.CompactThreshold = proto.Int32(n)
	status.Blocked = s.CompactBlocked
	if _, ok := as[IdleCompactor](a.agent(s.GetAgent())); ok && !s.GetNativeTerminal() {
		status.EffectiveThreshold = proto.Int64(idlecompact.Threshold(n, s.CompactWindow))
	}
	history, err := recentCompactions(c.Tx, s.Id, m.Page)
	if err != nil {
		return err
	}
	status.Recent, status.PreviousPage = history.Recent, history.PreviousPage
	return setCallResult(c, mustMarshal(status))
}

func sourceName(source apppb.TriggerSource) string {
	switch source {
	case apppb.TriggerSource_TRIGGER_SOURCE_NODE_THRESHOLD:
		return "node_threshold"
	case apppb.TriggerSource_TRIGGER_SOURCE_AGENT_NATIVE:
		return "agent_native"
	case apppb.TriggerSource_TRIGGER_SOURCE_USER:
		return "user"
	case apppb.TriggerSource_TRIGGER_SOURCE_TOKEN:
		return "token"
	}
	return "unknown"
}

func priorityOf(m *apppb.QueuedMessage) string {
	if m.GetPriority() == "urgent" {
		return "urgent"
	}
	return "normal"
}

func (q *sessionQueue) compactStatus(s *apppb.Session) (*apppb.CompactStatus, error) {
	enabled, err := promotion(q.tx, s)
	if err != nil {
		return nil, err
	}
	mode := s.GetCompactPriority()
	if mode == "" {
		mode = "inherit"
	}
	status := &apppb.CompactStatus{Mode: mode, Enabled: proto.Bool(enabled), CompactedBefore: proto.Bool(s.GetCompactedBefore())}
	for i, id := range q.index.Order {
		m, err := q.entry(id)
		if err != nil {
			return nil, err
		}
		if m.GetCommand().GetCompact() != nil {
			status.Pending = append(status.Pending, &apppb.PendingCompact{QueueId: id, Position: uint32(i + 1), Priority: priorityOf(m), TriggerSource: sourceName(m.GetTriggerSource())})
		}
	}
	status.Count = proto.Uint32(uint32(len(status.Pending)))
	return status, nil
}
