package fakeagent

import (
	"context"

	"github.com/openvandra/vandra/internal/apppb"
)

func (Agent) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return &apppb.AgentAccount{Label: "Test plan", Email: "gardener@example.invalid"}, nil, nil
}
