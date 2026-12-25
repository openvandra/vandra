package main

import (
	"context"
	"testing"

	"github.com/openvandra/vandra/internal/exit"
)

func TestHostedExitPolicyGuardsEveryTurn(t *testing.T) {
	e := &exitEngines{nodeHosted: true, states: map[string]exitAgentStatus{"claude": {Allowed: true, Own: true, account: "selected"}}}
	h := &exit.Host{Server: exit.Server{Engines: e}}
	ctx := context.Background()
	if err := h.Use(ctx, "claude", ""); err == nil {
		t.Fatal("child served before policy arrived")
	}
	if err := e.setPolicy([]exit.LendingPolicy{{Agent: "claude", Bridges: true, Own: true}}); err != nil {
		t.Fatal(err)
	}
	if err := h.Use(ctx, "claude", ""); err == nil {
		t.Fatal("missing Node account allowed a turn")
	}
	if err := e.setPolicy([]exit.LendingPolicy{{Agent: "claude", Bridges: true, Own: true, HomeAccount: "selected"}}); err != nil {
		t.Fatal(err)
	}
	if err := h.Use(ctx, "claude", ""); err != nil {
		t.Fatal(err)
	}
	for _, account := range []string{"other", ""} {
		e.states["claude"] = exitAgentStatus{Allowed: true, Own: true, account: account}
		if err := h.Use(ctx, "claude", ""); err == nil {
			t.Fatal("changed or unknown Exit account allowed a turn")
		}
		if err := h.Use(ctx, "claude", "provider"); err != nil {
			t.Fatal("account change blocked endpoint", err)
		}
	}
	e.states["claude"] = exitAgentStatus{Allowed: true, Own: true, account: "selected"}
	if err := e.setPolicy([]exit.LendingPolicy{{Agent: "claude", Bridges: true}}); err != nil {
		t.Fatal(err)
	}
	if err := h.Use(ctx, "claude", ""); err == nil {
		t.Fatal("own configuration off still allowed a turn")
	}
	if err := h.Use(ctx, "claude", "provider"); err != nil {
		t.Fatal("own policy blocked endpoint", err)
	}
	if err := e.setPolicy([]exit.LendingPolicy{{Agent: "claude"}}); err != nil {
		t.Fatal(err)
	}
	if err := h.Use(ctx, "claude", "provider"); err == nil {
		t.Fatal("bridge restriction still allowed a turn")
	}
	if allowed, own := h.AnswersBridges(ctx, "claude"); allowed || own {
		t.Fatal("restricted engine still listed")
	}
}
