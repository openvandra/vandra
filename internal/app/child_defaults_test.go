package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

// modeledCaller is the messaging fixture's agent with modeledGate's models.
type modeledCaller struct{ *caller }

func (modeledCaller) Models(context.Context) ([]*apppb.Model, error) {
	return modeledGate{}.Models(context.Background())
}

func TestStartedSessionsFollowTheDefaults(t *testing.T) {
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent {
		return modeledCaller{&caller{gate: g, hold: make(chan struct{})}}
	}, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") }))
	cwd := t.TempDir()
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sidA, Title: "a", Cwd: cwd})
	f.must("provider.save", endpoint())
	start := func(args map[string]any) *apppb.Session {
		t.Helper()
		args["prompt"], args["wait_seconds"] = "go", 4
		got := f.call(sidA, "session_start", args)
		p, err := uri.Parse(got["session"].(string))
		if err != nil {
			t.Fatalf("start: %v", got)
		}
		return f.session(p.Session.String())
	}
	run := func(s *apppb.Session) string {
		return s.GetAgent() + "/" + s.GetProvider() + "/" + s.GetModel() + "/" + s.GetEffort()
	}
	// An agent this Node lacks is passed over; the provider's model has
	// no efforts, so the one asked for gives way to its default.
	f.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agent: "absent", Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Provider: pid, Model: "net-model"}, Effort: "high"},
	}}})
	if got := run(start(map[string]any{})); got != "gate/"+pid+"/net-model/" {
		t.Fatalf("network default: %s", got)
	}
	// A model named alone still runs through the default's provider.
	if got := run(start(map[string]any{"model": "named-model"})); got != "gate/"+pid+"/named-model/" {
		t.Fatalf("model named alone: %s", got)
	}
	// The project's override wins, part by part, but a provider this Node
	// does not have is passed over.
	other := "otheraaaaaaaaaaaaaaaaaaaaa"
	f.must("project.child_defaults", &apppb.SetProjectChildDefaults{Path: cwd, Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Provider: other, Model: "gone"}},
	}}})
	if got := run(start(map[string]any{})); got != "gate/"+pid+"/net-model/" {
		t.Fatalf("missing provider: %s", got)
	}
	f.must("project.child_defaults", &apppb.SetProjectChildDefaults{Path: cwd, Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Model: "big"}},
	}}})
	if got := run(start(map[string]any{})); got != "gate//big/high" {
		t.Fatalf("project override: %s", got)
	}
	// What the call names wins.
	if got := run(start(map[string]any{"provider": "own", "model": "big", "effort": "low"})); got != "gate//big/low" {
		t.Fatalf("named: %s", got)
	}
	// Removing the override follows the Network again.
	f.must("project.child_defaults", &apppb.SetProjectChildDefaults{Path: cwd, Defaults: &apppb.ChildDefaults{}})
	if n := len(f.rows(projectDefaults)); n != 0 {
		t.Fatalf("%d overrides kept", n)
	}
}

func TestADefaultModelItsProviderNoLongerListsIsPassedOver(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	f.must("provider.save", endpoint("listed"))
	cwd := f.session(sidA).GetCwd()
	f.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Provider: pid, Model: "listed"}},
	}}})
	f.must("project.child_defaults", &apppb.SetProjectChildDefaults{Path: cwd, Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Provider: pid, Model: "delisted"}},
	}}})
	got := f.call(sidA, "session_start", map[string]any{"prompt": "go", "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatalf("start: %v", got)
	}
	if s := f.session(p.Session.String()); s.GetProvider() != pid || s.GetModel() != "listed" {
		t.Fatalf("ran %v", s)
	}
}

func TestAModelIsNotNamedForAnAgentThatOffersNoChoice(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	f.must("provider.save", endpoint("listed"))
	cwd := f.session(sidA).GetCwd()
	f.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Provider: pid, Model: "listed"}},
	}}})
	// gate lists no models of its own.
	f.must("project.child_defaults", &apppb.SetProjectChildDefaults{Path: cwd, Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Model: "named"}},
	}}})
	got := f.call(sidA, "session_start", map[string]any{"prompt": "go", "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatalf("start: %v", got)
	}
	if s := f.session(p.Session.String()); s.GetProvider() != pid || s.GetModel() != "listed" {
		t.Fatalf("ran %v", s)
	}
}

func TestChildDefaultsAreCheckedAndShared(t *testing.T) {
	f := newFixture(t)
	for _, d := range []*apppb.ChildDefaults{
		{Agent: "Not An Id"},
		{Agents: []*apppb.AgentDefault{{Agent: "gate", Effort: "low"}, {Agent: "gate", Effort: "high"}}},
		{Agents: []*apppb.AgentDefault{{Agent: "gate", Model: &apppb.DefaultModel{Provider: "relay"}}}},
		{Agents: []*apppb.AgentDefault{{Agent: "gate", Model: &apppb.DefaultModel{Model: "no spaces"}}}},
	} {
		f.reject("invalid", "child_defaults.save", &apppb.SaveChildDefaults{Defaults: d})
	}
	f.reject("invalid", "project.child_defaults", &apppb.SetProjectChildDefaults{Path: "relative", Defaults: &apppb.ChildDefaults{Agent: "gate"}})

	// Only the Network's other Nodes may ask for it.
	for _, peer := range []keywire.Peer{{Role: keywire.RoleMember}, {Role: keywire.RoleOwner, Node: keywire.NodeID{9}}} {
		var r *state.Rejection
		if _, err := (defaultsSharer{f.app}).Query(f.ctx, peer, nil); !errors.As(err, &r) || r.Code != "forbidden" {
			t.Fatalf("%v asked: %v", peer, err)
		}
	}

	// Another Node's newer setting replaces this one's, an older one or
	// one from too far ahead does not.
	f.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agent: "gate"}})
	held := func() *apppb.ChildDefaults {
		d := &apppb.ChildDefaults{}
		if err := proto.Unmarshal(f.rows(childDefaults)[childDefaultsID], d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	at := held().GetChangedMs()
	take := func(d *apppb.ChildDefaults) {
		t.Helper()
		b, _ := proto.Marshal(d)
		theirs, ok, err := readSharedDefaults(b, time.Now())
		if err != nil || !ok {
			return
		}
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error { _, err := takeChildDefaults(tx, theirs); return err }); err != nil {
			t.Fatal(err)
		}
	}
	take(&apppb.ChildDefaults{Agent: "older", ChangedMs: at - 1})
	take(&apppb.ChildDefaults{Agent: "ahead", ChangedMs: time.Now().Add(48 * time.Hour).UnixMilli()})
	if got := held().GetAgent(); got != "gate" {
		t.Fatalf("took %q", got)
	}
	take(&apppb.ChildDefaults{Agent: "newer", ChangedMs: at + 1})
	if got := held().GetAgent(); got != "newer" {
		t.Fatalf("kept %q", got)
	}
}
