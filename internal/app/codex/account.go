package codex

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

type accountReply struct {
	Account *struct {
		Type     string `json:"type"`
		Email    string `json:"email"`
		PlanType string `json:"planType"`
	} `json:"account"`
	RequiresOpenaiAuth bool `json:"requiresOpenaiAuth"`
}

func (a *Agent) Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	r, err := a.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	account, err := readAccount(ctx, r)
	return account, nil, err
}

func readAccount(ctx context.Context, r *rpc) (*apppb.AgentAccount, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var reply accountReply
	if err := r.call(ctx, "account/read", map[string]any{}, &reply); err != nil {
		return nil, err
	}
	n := reply.Account
	if n == nil && reply.RequiresOpenaiAuth {
		return nil, app.ErrSignedOut
	}
	if n == nil {
		return nil, nil
	}
	switch n.Type {
	case "apiKey":
		return &apppb.AgentAccount{Label: "API key"}, nil
	case "amazonBedrock":
		return &apppb.AgentAccount{Label: "Amazon Bedrock"}, nil
	case "chatgpt":
		return &apppb.AgentAccount{Label: planLabel(n.PlanType), Email: n.Email}, nil
	}
	return nil, nil
}

func reportAccount(ctx context.Context, r *rpc, out app.Output) error {
	account, err := readAccount(ctx, r)
	if errors.Is(err, app.ErrSignedOut) {
		account, err = nil, nil
	}
	if err != nil {
		slog.Warn("agent account read failed", "agent", "codex", "cause", bridge.ParseCause(err.Error()).Class)
		return nil
	}
	return out.Account(account, nil)
}

func planLabel(plan string) string {
	names := map[string]string{
		"free": "Free", "go": "Go", "plus": "Plus", "pro": "Pro",
		"prolite": "Pro Lite", "promax": "Pro Max", "team": "Team",
	}
	name := names[plan]
	switch {
	case plan == "business" || strings.HasPrefix(plan, "self_serve_business_"):
		name = "Business"
	case plan == "enterprise" || plan == "ent26" || strings.HasPrefix(plan, "enterprise_cbp_"):
		name = "Enterprise"
	case strings.HasPrefix(plan, "edu"):
		name = "Edu"
	}
	if name == "" {
		return "ChatGPT"
	}
	return "ChatGPT " + name
}
