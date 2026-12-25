package app

import (
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestSessionUpdateSwitchesToExit(t *testing.T) {
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, exitHost(t), f)
	f.app.mu.Lock()
	f.app.models["gate"] = []*apppb.Model{{Id: "local", Efforts: []*apppb.Effort{{Id: "high"}}}, {Id: "claude-x"}}
	f.app.mu.Unlock()
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Model: proto.String("local"), Effort: proto.String("high")})
	f.call(sidA, "session_update", map[string]any{"provider": p.Id})
	if s := f.session(sidA); s.Provider != p.Id || s.Model != "synthetic-model" || s.Effort != "" {
		t.Fatalf("unexpected Exit choice %q %q %q", s.Provider, s.Model, s.Effort)
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(""), Model: proto.String("claude-x")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id})
	if s := f.session(sidA); s.Provider != p.Id || s.Model != "claude-x" {
		t.Fatal("lost a compatible model on switch")
	}
}

func TestSessionUpdateRejectsUnavailableExit(t *testing.T) {
	host := exitHost(t)
	w := syntheticWindow("five_hour", "gate")
	w.UsedFraction = proto.Float64(1)
	limitsMust(t, host.srv.Update(host.ctx, func(tx state.Tx) error {
		return observeLimits(tx, "gate", nil, "", []*apppb.LimitWindow{w})
	}))
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	change := &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id}
	f.reject("unavailable", "session.update", change)
	if s := f.session(sidA); s.Provider != "" {
		t.Fatal("switched to an exhausted Exit")
	}
}

func TestExitSwitchRequiresAvailableGrant(t *testing.T) {
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, exitHost(t), f)
	change := &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id}
	f.app.exitOff.Store(true)
	f.reject("unavailable", "session.update", change)
	f.app.exitOff.Store(false)
	for _, status := range []string{"expired", "revoked", ""} {
		limitsMust(t, f.srv.Update(f.ctx, func(tx state.Tx) error {
			return putMessage(tx, sharePrivate, "exit-usage/"+p.ExitId, &apppb.ExitStatus{Id: p.ExitId, Reachability: status})
		}))
		if status == "" {
			f.app.exitFailing(p.ExitId)
		}
		f.reject("unavailable", "session.update", change)
	}
	if s := f.session(sidA); s.Provider != "" {
		t.Fatal("unavailable Exit replaced the session provider")
	}
}

func TestExitSwitchChecksSelectedModelQuota(t *testing.T) {
	host := exitHost(t)
	host.app.mu.Lock()
	host.app.models["gate"] = []*apppb.Model{{Id: "opus", Resolved: "claude-opus"}, {Id: "sonnet"}}
	host.app.mu.Unlock()
	w := syntheticWindow("seven_day_opus", "gate")
	w.Kind, w.Status, w.UsedFraction = apppb.LimitKind_LIMIT_KIND_MODEL_WEEK, apppb.LimitStatus_LIMIT_STATUS_REACHED, nil
	limitsMust(t, host.srv.Update(host.ctx, func(tx state.Tx) error {
		return observeLimits(tx, "gate", nil, "", []*apppb.LimitWindow{w})
	}))
	f, _, _, _ := newNodeFixtures(t, withBridges(t))
	p := addRouterExit(t, host, f)
	f.reject("unavailable", "session.update", &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id, Model: proto.String("opus")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: &p.Id, Model: proto.String("sonnet")})
}

func TestSessionUpdateNonExitProviderAndModelClearIncompatibleInheritedChoices(t *testing.T) {
	f := newProvidedFixture(t)
	create(f)
	f.must("provider.save", endpoint("relay-a", "relay-b"))
	// Start on own model "big" with effort "high".
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big"), Effort: proto.String("high")})
	// Switching only provider to an endpoint that does not offer "big" or efforts
	// must reset model to the endpoint's default and clear incompatible effort.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid)})
	if s := f.session(sid); s.GetProvider() != pid || s.GetModel() != "relay-a" || s.GetEffort() != "" || s.GetCustomModel() {
		t.Fatalf("after switching to endpoint: provider=%q model=%q effort=%q custom=%v", s.GetProvider(), s.GetModel(), s.GetEffort(), s.GetCustomModel())
	}
	// Switching back to own configuration without naming a model clears the
	// endpoint-only model instead of carrying it back as a custom model.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String("")})
	if s := f.session(sid); s.GetProvider() != "" || s.GetModel() != "" || s.GetEffort() != "" || s.GetCustomModel() {
		t.Fatalf("after switching back to own: provider=%q model=%q effort=%q custom=%v", s.GetProvider(), s.GetModel(), s.GetEffort(), s.GetCustomModel())
	}
	// Switching only model to one without efforts clears inherited effort,
	// whereas explicitly requesting an unsupported effort is still rejected.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big"), Effort: proto.String("high")})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String(""), Effort: proto.String("high")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("")})
	if s := f.session(sid); s.GetModel() != "" || s.GetEffort() != "" {
		t.Fatalf("after switching to model without effort: model=%q effort=%q", s.GetModel(), s.GetEffort())
	}
}

func TestUnknownBridgeRejectsExplicitEffortAndPreservesKnownSemantics(t *testing.T) {
	f := newProvidedFixture(t)
	create(f)
	bridgeID := "bridgeaaaaaaaaaaaaaaaaaaaa"
	bridgeNode := "node-remote-synthetic"
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(&apppb.Provider{
			Id:     bridgeID,
			Name:   "Remote Bridge",
			Kind:   apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
			Node:   bridgeNode,
			Engine: "gate",
		})
		if err != nil {
			return err
		}
		return tx.Put(providers, bridgeID, b)
	}); err != nil {
		t.Fatal(err)
	}

	// Explicit effort on an unknown bridge is rejected (including long and control-char values).
	for _, badEffort := range []string{"high", strings.Repeat("x", 512), "low\x00bad"} {
		f.reject("invalid", "session.create", &apppb.CreateSession{
			Agent: "gate", Id: "c" + sid[1:], Title: "t", Cwd: t.TempDir(),
			Provider: bridgeID, Model: "m1", Effort: badEffort,
		})
	}

	// Switching from own model+effort to an unknown bridge with effort=nil clears
	// inherited effort and leaves CustomModel=false.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("big"), Effort: proto.String("high")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(bridgeID)})
	if s := f.session(sid); s.GetProvider() != bridgeID || s.GetModel() != "" || s.GetEffort() != "" || s.GetCustomModel() {
		t.Fatalf("after switching to unknown bridge: provider=%q model=%q effort=%q custom=%v", s.GetProvider(), s.GetModel(), s.GetEffort(), s.GetCustomModel())
	}

	// Explicit effort on session.update while bridge models are unknown is rejected.
	for _, badEffort := range []string{"high", strings.Repeat("x", 512), "low\nbad"} {
		f.reject("invalid", "session.update", &apppb.UpdateSession{
			SessionId: sid, Provider: proto.String(bridgeID), Model: proto.String("m1"), Effort: proto.String(badEffort),
		})
	}

	// Once bridge offers are known, valid offered (model, effort) succeeds and invalid effort is rejected.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		b, err := proto.Marshal(&apppb.Engines{
			Engines: []*apppb.Engine{{
				Agent: "gate",
				Models: []*apppb.Model{{
					Id:      "m1",
					Name:    "Model 1",
					Efforts: []*apppb.Effort{{Id: "high", Name: "High"}},
				}},
			}},
		})
		if err != nil {
			return err
		}
		return tx.Put(bridgeOffers, bridgeNode, b)
	}); err != nil {
		t.Fatal(err)
	}
	f.reject("invalid", "session.update", &apppb.UpdateSession{
		SessionId: sid, Provider: proto.String(bridgeID), Model: proto.String("m1"), Effort: proto.String("max"),
	})
	f.must("session.update", &apppb.UpdateSession{
		SessionId: sid, Provider: proto.String(bridgeID), Model: proto.String("m1"), Effort: proto.String("high"),
	})
	if s := f.session(sid); s.GetProvider() != bridgeID || s.GetModel() != "m1" || s.GetEffort() != "high" || s.GetCustomModel() {
		t.Fatalf("after known bridge update: provider=%q model=%q effort=%q custom=%v", s.GetProvider(), s.GetModel(), s.GetEffort(), s.GetCustomModel())
	}
}
