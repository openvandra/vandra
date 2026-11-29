package app

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/refs"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

// startOn has session A of from start a session on Node two with args,
// and says what two made of it and the reference A was given.
func startOn(t *testing.T, from, two *fixture, args map[string]any) (*apppb.Session, refs.Part) {
	t.Helper()
	args["prompt"], args["node"], args["wait_seconds"] = "go", "two", 4
	got := from.call(sidA, "session_start", args)
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatalf("start: %v", got)
	}
	parts := refs.Parse(got["ref"].(string))
	if len(parts) != 1 || parts[0].Tag == nil {
		t.Fatalf("ref %q", got["ref"])
	}
	return two.session(p.Session.String()), parts[0]
}

func TestTheNodeItStartsOnDecidesWhatTheCallLeavesOut(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	two.must("provider.save", endpoint("kept-model", "project-model"))
	// A's Node keeps a choice for its agent, two's project sets another.
	one.must("start.settings", &apppb.StartSettings{Auto: true, Choices: []*apppb.StartChoice{{Agent: "gate", Provider: pid, Model: "kept-model"}}})
	cwd := t.TempDir()
	two.must("project.child_defaults", &apppb.SetProjectChildDefaults{Path: cwd, Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Provider: pid, Model: "project-model"}},
	}}})
	if s, _ := startOn(t, one, two, map[string]any{"cwd": cwd}); s.GetModel() != "project-model" {
		t.Fatalf("the kept choice won: %v", s)
	}
	// Where two's defaults set nothing, the kept choice still fills in.
	if s, _ := startOn(t, one, two, map[string]any{"cwd": t.TempDir()}); s.GetModel() != "kept-model" {
		t.Fatalf("the kept choice was lost: %v", s)
	}
}

// withOther gives Node two a second agent, "other".
func withOther(t *testing.T) func(*App) {
	return func(a *App) {
		if a.Nodes.(*testNodes).SelfName() != "two" {
			return
		}
		g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1), steered: make(chan string, 4)}
		a.gens.register(Offered{ID: "other", Name: "Other", Agent: &caller{gate: g, hold: make(chan struct{})}}, "")
	}
}

func TestARemoteDefaultAgentIsTheOneReferenced(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, withOther(t))
	two.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agent: "other"}})
	s, ref := startOn(t, one, two, map[string]any{"cwd": t.TempDir()})
	if s.GetAgent() != "other" || ref.Tag.Attrs["agent"] != "other" {
		t.Fatalf("started %q, referenced as %q", s.GetAgent(), ref.Tag.Attrs["agent"])
	}
}

func TestAChoiceKeptForOneAgentIsNotGivenToAnother(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t, withOther(t), func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	two.must("provider.save", endpoint("kept-model"))
	one.must("start.settings", &apppb.StartSettings{Auto: true, Choices: []*apppb.StartChoice{
		{Agent: "gate", Provider: pid, Model: "kept-model", Effort: "high", Permission: "full"},
	}})
	two.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agent: "other"}})
	s, _ := startOn(t, one, two, map[string]any{"cwd": t.TempDir()})
	if s.GetAgent() != "other" || s.GetProvider() != "" || s.GetModel() != "" || s.GetEffort() != "" || s.GetPermission() != "ask" {
		t.Fatalf("other took gate's kept choice: %v", s)
	}
}

func TestAnAgentCannotForgeAKeptLevel(t *testing.T) {
	one, two, oneNodes, _ := newNodeFixtures(t)
	forged := map[string]any{"Agent": "gate", "Permission": "full"}
	// Through session_start, here and on another Node: dropped.
	got := one.call(sidA, "session_start", map[string]any{"prompt": "go", "kept": forged, "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatalf("start: %v", got)
	}
	if s := one.session(p.Session.String()); s.GetPermission() != "ask" {
		t.Fatalf("here at %q", s.GetPermission())
	}
	if s, _ := startOn(t, one, two, map[string]any{"cwd": t.TempDir(), "kept": forged}); s.GetPermission() != "ask" {
		t.Fatalf("there at %q", s.GetPermission())
	}
	// Sent straight to the other Node, it is held to the starter's level.
	c, err := one.app.callerOf(one.ctx, sidA)
	if err != nil {
		t.Fatal(err)
	}
	in := startArgs{Prompt: "go", Cwd: t.TempDir(), Kept: &keptChoiceOf{Agent: "gate", Permission: "full"}}
	var r *state.Rejection
	if _, err := one.app.actOn(one.ctx, oneNodes.other.ID, c, "session_start", in); !errors.As(err, &r) || r.Code != "forbidden" {
		t.Fatalf("forged level: %v", err)
	}
}

func TestTheNetworksNodesShareTheSetting(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	one.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agent: "gate", Agents: []*apppb.AgentDefault{{Agent: "gate", Effort: "high"}}}})
	deadline := time.Now().Add(4 * time.Second)
	for {
		d := &apppb.ChildDefaults{}
		if b, ok := two.rows(childDefaults)[childDefaultsID]; ok {
			if err := proto.Unmarshal(b, d); err != nil {
				t.Fatal(err)
			}
			if d.GetAgent() == "gate" && agentDefault(d, "gate").GetEffort() == "high" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("two holds %v", d)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
