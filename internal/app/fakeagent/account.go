package fakeagent

import (
	"context"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func (Agent) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return &apppb.AgentAccount{Label: "Test plan", Email: "gardener@example.invalid"}, nil, nil
}
