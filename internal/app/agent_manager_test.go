package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/app/internal/agentfind"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// fakeMachine is what the manager finds and starts: programs by agent
// id, and the agents it started.
type fakeMachine struct {
	t        *testing.T
	mu       sync.Mutex
	programs map[string][]agentfind.Observation
	launches []AgentLaunch
	gates    []*gate
	queries  []agentfind.Query
	// wrap, if set, makes each agent started of its gate.
	wrap func(*gate) Agent
}

// gate is the agent the manager started i-th.
func (m *fakeMachine) gate(i int) *gate {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gates[i]
}

func (m *fakeMachine) find(_ context.Context, q agentfind.Query) ([]agentfind.Observation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queries = append(m.queries, q)
	return m.programs[q.Agent], nil
}

func (m *fakeMachine) launch(_ context.Context, l AgentLaunch) (Agent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.launches = append(m.launches, l)
	g := newGate(m.t)
	m.gates = append(m.gates, g)
	if m.wrap != nil {
		return m.wrap(g), nil
	}
	return g, nil
}

func (m *fakeMachine) install(agent, id, fingerprint string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.programs[agent] = []agentfind.Observation{{
		Installation: &apppb.AgentInstallation{Id: id, Path: "/opt/" + agent + "/" + fingerprint, Availability: apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE},
		Fingerprint:  fingerprint,
	}}
}

func (m *fakeMachine) started() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.launches)
}

var testCatalog = []agentcatalog.Recipe{
	{ID: "alpha", Name: "Alpha", Plugin: "alpha", Names: []string{"alpha"}, Automatic: true, Methods: []agentcatalog.Method{
		{Method: apppb.InstallMethod_INSTALL_METHOD_NPM, Package: "alpha", Latest: agentcatalog.Source{Kind: agentcatalog.SourceNPM, URL: "https://registry.example/alpha", Channel: "latest"}, Install: []string{"npm", "install", "--global", "{package}@{version}"}, Update: []string{"npm", "install", "--global", "--prefix", "{prefix}", "{package}@{version}"}, UserPrefix: "~/.local"},
	}},
	{ID: "beta", Name: "Beta", Plugin: "beta", Names: []string{"beta"}},
}

// newManaged is a fixture whose Node manages its agents on machine,
// beside the gate it offers itself.
func newManaged(t *testing.T, given ...GivenAgent) (*fixture, *fakeMachine) {
	return newManagedWith(t, nil, given...)
}

// newManagedWith is newManaged, its manager prepared by setup before the
// Node runs.
func newManagedWith(t *testing.T, setup func(*manager, *fakeMachine), given ...GivenAgent) (*fixture, *fakeMachine) {
	machine := &fakeMachine{t: t, programs: map[string][]agentfind.Observation{}}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.mgr = newManager(a, testCatalog, machine.find, machine.launch, given)
		a.mgr.automatic = true
		a.manager = a.mgr
		if setup != nil {
			setup(a.mgr, machine)
		}
	})
	return f, machine
}

func (f *fixture) config(id string) *apppb.AgentConfig {
	f.t.Helper()
	b, ok := f.rows(agentConfigs)[id]
	if !ok {
		return nil
	}
	c := &apppb.AgentConfig{}
	if err := proto.Unmarshal(b, c); err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) offers(id string) bool {
	_, ok := f.rows(agents)[id]
	return ok
}

func (f *fixture) rejectManage(code, name string, m proto.Message) {
	f.t.Helper()
	var rej *state.Rejection
	if err := f.manage(name, member, m); !errors.As(err, &rej) || rej.Code != code {
		f.t.Fatalf("%s: %v, want %s", name, err, code)
	}
}

func TestFoundCatalogAgentsAreAddedUntilRemoved(t *testing.T) {
	f, machine := newManaged(t)
	machine.install("alpha", "aaaaaaaaaaaaaaaa", "1")
	machine.install("beta", "bbbbbbbbbbbbbbbb", "1")
	f.app.mgr.reconcile(f.ctx)
	if c := f.config("alpha"); c == nil || !c.GetEnabled() || !f.offers("alpha") {
		t.Fatalf("an automatic catalog agent found was not added and run: %v", c)
	}
	if f.config("beta") != nil || f.offers("beta") {
		t.Fatal("a catalog agent that is not automatic was added by itself")
	}
	if err := f.manage("agent.remove", member, &apppb.RemoveAgent{Id: "alpha", ExpectedRevision: 1}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	f.app.mgr.reconcile(f.ctx)
	if c := f.config("alpha"); !c.GetRemoved() || f.offers("alpha") || machine.started() != 1 {
		t.Fatalf("a removed agent was added again: %v, started %d times", c, machine.started())
	}
	f.rejectManage("conflict", "agent.add", &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "beta"}, Enabled: true})
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	if c := f.config("alpha"); c.GetRemoved() || c.GetRevision() != 3 || !f.offers("alpha") {
		t.Fatalf("agent.add did not bring a removed agent back: %v", c)
	}
}

func TestATurnedOffAgentStaysOff(t *testing.T) {
	f, machine := newManaged(t)
	machine.install("alpha", "aaaaaaaaaaaaaaaa", "1")
	f.app.mgr.reconcile(f.ctx)
	f.rejectManage("conflict", "agent.configure", &apppb.ConfigureAgent{Id: "alpha", ExpectedRevision: 7, Enabled: proto.Bool(false)})
	if err := f.manage("agent.configure", member, &apppb.ConfigureAgent{Id: "alpha", ExpectedRevision: 1, Enabled: proto.Bool(false)}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	f.app.mgr.reconcile(f.ctx)
	if c := f.config("alpha"); c.GetEnabled() || f.offers("alpha") {
		t.Fatalf("a turned off agent runs: %v", c)
	}
}

func TestAnUpgradedProgramRunsAsANewGeneration(t *testing.T) {
	f, machine := newManaged(t)
	machine.install("alpha", "aaaaaaaaaaaaaaaa", "1")
	f.app.mgr.reconcile(f.ctx)
	f.app.mgr.reconcile(f.ctx)
	if machine.started() != 1 {
		t.Fatalf("an unchanged program was started %d times", machine.started())
	}
	machine.install("alpha", "aaaaaaaaaaaaaaaa", "2")
	f.app.mgr.reconcile(f.ctx)
	var row apppb.Agent
	if err := proto.Unmarshal(f.rows(agents)["alpha"], &row); err != nil || row.GetGeneration() != 2 || machine.started() != 2 {
		t.Fatalf("after an upgrade: generation %d, started %d times", row.GetGeneration(), machine.started())
	}
	if l := machine.launches[1]; l.Plugin != "alpha" || !strings.HasSuffix(l.Program, "/2") {
		t.Fatalf("launched %+v", l)
	}
	machine.mu.Lock()
	machine.programs["alpha"] = nil
	machine.mu.Unlock()
	f.app.mgr.reconcile(f.ctx)
	if f.offers("alpha") {
		t.Fatal("an agent whose program is gone is still offered")
	}
	var found apppb.AgentInstallations
	if err := proto.Unmarshal(f.rows(agentInstallations)["alpha"], &found); err != nil || found.GetProblem() == "" {
		t.Fatalf("no problem published for a missing program: %v", &found)
	}
}

func TestGivenAgentsAreAddedOnce(t *testing.T) {
	f, machine := newManaged(t, GivenAgent{ID: "mine", Argv: []string{"/opt/mine/run", "--plugin"}})
	machine.install("mine", "cccccccccccccccc", "1")
	f.app.mgr.reconcile(f.ctx)
	c := f.config("mine")
	if c.GetCustom().GetExecutable() != "/opt/mine/run" || !f.offers("mine") {
		t.Fatalf("a given agent was not added and run: %v", c)
	}
	if l := machine.launches[0]; len(l.Argv) != 2 || l.Argv[1] != "--plugin" || l.Plugin != "" {
		t.Fatalf("launched %+v", l)
	}
	if err := f.manage("agent.remove", member, &apppb.RemoveAgent{Id: "mine", ExpectedRevision: 1}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	if !f.config("mine").GetRemoved() || f.offers("mine") {
		t.Fatal("a given agent removed was added again")
	}
}

func TestOperationsNeedTheirRequesterStillAMember(t *testing.T) {
	f := newFixture(t)
	devices := newFakeDevices()
	key := make([]byte, 32)
	key[0] = 1
	devices.stand("0100000000000000000000000000000000000000000000000000000000000000", "member")
	f.app.Devices = devices
	if !f.app.stillMember(key) {
		t.Fatal("a member was refused")
	}
	key[0] = 2
	if f.app.stillMember(key) || f.app.stillMember(nil) {
		t.Fatal("a device no longer a member was let through")
	}
}

func TestRefreshLooksOnlyAtAgentsTheNodeHas(t *testing.T) {
	f, machine := newManaged(t)
	machine.install("alpha", alphaInst, "1")
	f.app.mgr.reconcile(f.ctx)
	if err := f.manage("agent.refresh", member, &apppb.RefreshAgents{Agent: "alpha"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		f.rejectManage("not_found", "agent.refresh", &apppb.RefreshAgents{Agent: id})
	}
	f.app.mgr.mu.Lock()
	defer f.app.mgr.mu.Unlock()
	if n := len(f.app.mgr.refreshed); n != 1 {
		t.Fatalf("refresh keeps %d entries", n)
	}
}

func TestManagerPassesNativePatternsToFinder(t *testing.T) {
	f, machine := newManagedWith(t, func(m *manager, _ *fakeMachine) {
		m.native = func(r agentcatalog.Recipe) []string {
			return []string{"/home/u/.local/bin/" + r.ID}
		}
	})
	f.app.mgr.reconcile(f.ctx)
	machine.mu.Lock()
	autoQueries := append([]agentfind.Query(nil), machine.queries...)
	machine.queries = nil
	machine.mu.Unlock()
	if len(autoQueries) == 0 || len(autoQueries[len(autoQueries)-1].Native) != 1 || autoQueries[len(autoQueries)-1].Native[0] != "/home/u/.local/bin/alpha" {
		t.Fatalf("automatic query native = %+v", autoQueries)
	}
	if err := f.manage("agent.add", member, &apppb.AddAgent{Id: "alpha", Source: &apppb.AddAgent_Recipe{Recipe: "alpha"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.app.mgr.reconcile(f.ctx)
	machine.mu.Lock()
	cfgQueries := append([]agentfind.Query(nil), machine.queries...)
	machine.mu.Unlock()
	if len(cfgQueries) == 0 || len(cfgQueries[len(cfgQueries)-1].Native) != 1 || cfgQueries[len(cfgQueries)-1].Native[0] != "/home/u/.local/bin/alpha" {
		t.Fatalf("configured query native = %+v", cfgQueries)
	}
}

func TestManagerPassesDataDirToAgentLaunch(t *testing.T) {
	f, machine := newManagedWith(t, func(m *manager, machine *fakeMachine) {
		m.a.DataDir = "/pinned/state/dir"
		machine.install("alpha", "inst-1", "fp-1")
	})
	f.app.mgr.reconcile(f.ctx)
	machine.mu.Lock()
	defer machine.mu.Unlock()
	if len(machine.launches) != 1 || machine.launches[0].Dir != "/pinned/state/dir" {
		t.Fatalf("launches = %+v, want Dir=/pinned/state/dir", machine.launches)
	}
}
