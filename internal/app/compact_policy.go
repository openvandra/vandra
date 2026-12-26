package app

import (
	"context"

	"github.com/openvandra/keywire/go/state"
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
	b, ok, err := tx.Get(compactPolicies, "default")
	if err != nil || !ok {
		return !ok, err
	}
	var p apppb.CompactPolicy
	if err := proto.Unmarshal(b, &p); err != nil {
		return false, err
	}
	return p.GetEnabled(), nil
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
	if p.Enabled != nil {
		if err := putMessage(c.Tx, compactPolicies, "default", &p); err != nil {
			return err
		}
	} else {
		enabled, err := promotion(c.Tx, nil)
		if err != nil {
			return err
		}
		p.Enabled = proto.Bool(enabled)
	}
	return setCallResult(c, mustMarshal(&p))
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
	return setCallResult(c, mustMarshal(status))
}

func sourceName(source apppb.TriggerSource) string {
	switch source {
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
