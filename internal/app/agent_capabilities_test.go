package app

import (
	"context"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// plainAgent hides *gate's optional methods so only base Agent methods remain.
type plainAgent struct {
	g *gate
}

func (p plainAgent) Turn(ctx context.Context, s SessionRef, prompt Prompt, out Output) error {
	return p.g.Turn(ctx, s, prompt, out)
}
func (p plainAgent) History(ctx context.Context, limit int) ([]Past, error) {
	return p.g.History(ctx, limit)
}
func (p plainAgent) Permissions() []*apppb.PermissionLevel { return p.g.Permissions() }
func (p plainAgent) Transcript(s SessionRef) Transcript    { return p.g.Transcript(s) }
func (p plainAgent) Project(b []byte) ([]*apppb.Item, error) {
	return p.g.Project(b)
}

type capableAgent struct {
	plainAgent
}

func (capableAgent) Steer(context.Context, SessionRef, Prompt) error { return nil }
func (capableAgent) Compact(context.Context, SessionRef, Output) error {
	return nil
}
func (capableAgent) CompactWithInstructions(context.Context, SessionRef, Output, string) error {
	return nil
}
func (capableAgent) SetPermission(context.Context, SessionRef) error { return nil }
func (capableAgent) Reattach(context.Context, SessionRef, Output) error {
	return ErrNoTurn
}
func (capableAgent) PlanLimits(context.Context, bool) ([]*apppb.LimitWindow, error) {
	return nil, nil
}
func (capableAgent) Ledger(context.Context) ([]LedgerFile, error) { return nil, nil }
func (capableAgent) Meter() Meter                                 { return nil }

func readPublishedAgent(t *testing.T, f *fixture, id string) *apppb.Agent {
	t.Helper()
	if err := f.app.publishAgents(f.ctx); err != nil {
		t.Fatal(err)
	}
	var ag apppb.Agent
	err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		b, ok, err := tx.Get(agents, id)
		if err != nil {
			return err
		}
		if !ok {
			t.Fatalf("agent %q not published", id)
		}
		return proto.Unmarshal(b, &ag)
	})
	if err != nil {
		t.Fatal(err)
	}
	return &ag
}

func TestPublishAgentsReportsCapabilities(t *testing.T) {
	minimal := newFixtureWith(t, func(g *gate) Agent { return plainAgent{g: g} })
	ag := readPublishedAgent(t, minimal, "gate")
	if ag.GetSteer() || ag.GetCompact() || ag.GetCompactInstructions() || ag.GetLivePermission() || ag.GetReattach() || ag.GetPlanLimits() || ag.GetUsage() {
		t.Fatalf("plain agent reported unexpected capabilities: %+v", ag)
	}

	capable := newFixtureWith(t, func(g *gate) Agent { return capableAgent{plainAgent{g: g}} })
	ag = readPublishedAgent(t, capable, "gate")
	if !ag.GetSteer() || !ag.GetCompact() || !ag.GetCompactInstructions() || !ag.GetLivePermission() || !ag.GetReattach() || !ag.GetPlanLimits() || !ag.GetUsage() {
		t.Fatalf("capable agent missed capabilities: %+v", ag)
	}
}
