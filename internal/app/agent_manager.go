package app

import (
	"context"
	"encoding/hex"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/app/internal/agentfind"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// AgentLaunch is an agent for the Node to start a plugin for.
type AgentLaunch struct {
	ID, Name string
	// Plugin is the shipped plugin that runs it, by recipe; empty for a
	// custom agent, which Argv runs.
	Plugin string
	Argv   []string
	// Program is the installation chosen for it to run, and Path the
	// directories to put first on the search path it runs with; empty
	// leaves the plugin to find its program.
	Program string
	Path    []string
	// Version is Program's, as found; empty if unknown.
	Version string
	// ACP says the custom agent Argv runs speaks the Agent Client
	// Protocol, to be run through Vandra's ACP plugin.
	ACP bool
	// Dir is the Node's locked state directory; plugins store their files under it.
	Dir string
}

// GivenAgent is an agent the Node was told to run when it started: a
// catalog recipe, or a custom program by Argv, named Name or else by its
// recipe or id.
type GivenAgent struct {
	ID, Name string
	Recipe   string
	Argv     []string
	// ACP says the program Argv runs speaks the Agent Client Protocol.
	ACP bool
}

// AgentManagement has an App manage the agents it runs, set before
// Register.
type AgentManagement struct {
	// Launch starts an agent's plugin.
	Launch func(context.Context, AgentLaunch) (Agent, error)
	// Given are the agents the Node was told to run.
	Given []GivenAgent
	// Automatic adds the catalog's automatic agents found installed.
	Automatic bool
}

const (
	// reconcileEvery is how often the manager looks for the agents'
	// programs again unasked.
	reconcileEvery = time.Minute
	// refreshEvery is how soon "agent.refresh" may look for programs and
	// releases again.
	refreshEvery = time.Minute
	// launchTimeout bounds starting an agent's plugin.
	launchTimeout = 30 * time.Second
)

// manager owns the agents a Node runs: their configuration, the programs
// found for them, the generations started from those, and the installs
// and updates asked.
type manager struct {
	a       *App
	catalog []agentcatalog.Recipe
	find    func(context.Context, agentfind.Query) ([]agentfind.Observation, error)
	// observe looks at a path the person gave alone; nil leaves it to find.
	observe func(context.Context, agentfind.Query) (agentfind.Observation, error)
	launch  func(context.Context, AgentLaunch) (Agent, error)
	given   []GivenAgent
	poke    chan struct{}
	// automatic adds the catalog's automatic agents found installed; dirs
	// are the directories a recipe's programs are found in beyond the
	// search paths, and source where a method's newest release is
	// published for this Node; nil for none and Method.Latest.
	automatic bool
	dirs      func(agentcatalog.Recipe) []string
	native    func(agentcatalog.Recipe) []string
	source    func(agentcatalog.Recipe, agentcatalog.Method) agentcatalog.Source
	// plan plans installers; runPoke wakes the runner, and logs hold what
	// installers print; tasks counts an agent's sessions with background
	// tasks running, or fails where that is not known.
	plan    planner
	tasks   func(ctx context.Context, agent string) (int, error)
	runPoke chan struct{}
	logs    *operationLogs
	// check asks for newest releases and newer compares versions, nil if
	// unknown; latestPoke has them asked again at once.
	check      releaseChecker
	newer      func(installed, latest string) *bool
	latestPoke chan struct{}

	// reconciling is held by the one reconcile that runs at a time.
	reconciling sync.Mutex

	mu sync.Mutex
	// refreshed is when "agent.refresh" last looked, by agent ("" for
	// all).
	refreshed map[string]time.Time
	// found is nil until the first completed discovery, even on an empty Node.
	found map[string][]agentfind.Observation
	// launched is what each agent the manager started runs, by agent id.
	launched map[string]launched
	// published are the agents with a row in "agent-installations".
	published map[string]bool
	// stops stop the operation the runner holds, by id; signing are the
	// agents signing in now.
	stops     map[string]context.CancelFunc
	recording map[string]bool // ended, with a result still to save
	signing   map[string]bool
	// changingAgents and changingInstallations count the operations
	// changing each agent and installation now.
	changingAgents, changingInstallations map[string]int
	// latest are the newest releases last learned, by agent and
	// installation id; problems why each agent last could not run.
	latest   map[string]map[string]*apppb.AgentLatest
	problems map[string]string
}

func newManager(a *App, catalog []agentcatalog.Recipe, find func(context.Context, agentfind.Query) ([]agentfind.Observation, error), launch func(context.Context, AgentLaunch) (Agent, error), given []GivenAgent) *manager {
	return &manager{a: a, catalog: catalog, find: find, launch: launch, given: given, poke: make(chan struct{}, 1),
		refreshed: map[string]time.Time{}, launched: map[string]launched{}, published: map[string]bool{},
		runPoke: make(chan struct{}, 1), tasks: a.taskedOf, logs: newOperationLogs(a.logChanged), stops: map[string]context.CancelFunc{}, recording: map[string]bool{}, signing: map[string]bool{},
		changingAgents: map[string]int{}, changingInstallations: map[string]int{},
		latestPoke: make(chan struct{}, 1), latest: map[string]map[string]*apppb.AgentLatest{}, problems: map[string]string{}}
}

func (m *manager) recipe(id string) (agentcatalog.Recipe, bool) {
	for _, r := range m.catalog {
		if r.ID == id {
			return r, true
		}
	}
	return agentcatalog.Recipe{}, false
}

func (m *manager) archiveReady() bool {
	if !m.reconciling.TryLock() {
		return false
	}
	defer m.reconciling.Unlock()
	return m.found != nil
}

// wake has the manager look again soon.
func (m *manager) wake() {
	select {
	case m.poke <- struct{}{}:
	default:
	}
}

// loop reconciles every reconcileEvery and when woken, until ctx ends;
// Run reconciles once before it, so that the agents are there when the
// turns the last Node left are followed.
func (m *manager) loop(ctx context.Context) {
	t := time.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.poke:
		}
		m.reconcile(ctx)
	}
}

func (m *manager) Add(tx state.Tx, _ Origin, add *apppb.AddAgent) error {
	c, err := loadConfig(tx, add.GetId())
	if err != nil {
		return err
	}
	next := &apppb.AgentConfig{Id: add.GetId(), Name: add.GetName(), Enabled: add.GetEnabled(), Revision: 1, AddedMs: time.Now().UnixMilli()}
	switch s := add.GetSource().(type) {
	case *apppb.AddAgent_Recipe:
		r, ok := m.recipe(s.Recipe)
		if !ok {
			return &state.Rejection{Code: "not_found", Message: "no recipe " + s.Recipe + " for this Node"}
		}
		next.Source = &apppb.AgentConfig_Recipe{Recipe: s.Recipe}
		if next.Name == "" {
			next.Name = r.Name
		}
	case *apppb.AddAgent_Custom:
		next.Source = &apppb.AgentConfig_Custom{Custom: s.Custom}
	}
	if next.Name == "" {
		next.Name = next.Id
	}
	if add.Path != nil {
		if err := runnable(add.GetPath()); err != nil {
			return err
		}
		next.Path = add.GetPath()
	}
	if c != nil {
		if !c.GetRemoved() {
			return &state.Rejection{Code: "exists", Message: "agent " + c.GetId() + " is on this Node"}
		}
		// Its id stays the agent's its sessions name.
		if !sameSource(c, next) {
			return &state.Rejection{Code: "conflict", Message: "agent " + c.GetId() + " was another agent"}
		}
		next.Revision = c.GetRevision() + 1
	}
	if err := saveConfig(tx, next); err != nil {
		return err
	}
	m.wake()
	return nil
}

// runnable refuses a path given for a program where there is none to run.
func runnable(path string) error {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return invalid("there is no program to run at " + path)
	}
	return nil
}

func sameSource(x, y *apppb.AgentConfig) bool {
	return x.GetRecipe() == y.GetRecipe() && proto.Equal(x.GetCustom(), y.GetCustom())
}

// changeable is agent id's row, which a command naming revision may
// change.
func changeable(tx state.Tx, id string, revision int64) (*apppb.AgentConfig, error) {
	c, err := loadConfig(tx, id)
	if err != nil {
		return nil, err
	}
	if c == nil || c.GetRemoved() {
		return nil, &state.Rejection{Code: "not_found", Message: "no agent " + id + " on this Node"}
	}
	if c.GetRevision() != revision {
		return nil, &state.Rejection{Code: "conflict", Message: "agent " + id + " changed meanwhile"}
	}
	return c, nil
}

func (m *manager) Configure(tx state.Tx, _ Origin, set *apppb.ConfigureAgent) error {
	c, err := changeable(tx, set.GetId(), set.GetExpectedRevision())
	if err != nil {
		return err
	}
	if set.Name != nil {
		c.Name = set.GetName()
	}
	if set.Enabled != nil {
		c.Enabled = set.GetEnabled()
	}
	if set.Installation != nil {
		c.Installation, c.Path = set.GetInstallation(), ""
	}
	if set.Path != nil {
		if c.GetCustom() != nil {
			return invalid("a custom agent's executable is its program")
		}
		if err := runnable(set.GetPath()); err != nil {
			return err
		}
		c.Path, c.Installation = set.GetPath(), ""
	}
	c.Revision++
	if err := saveConfig(tx, c); err != nil {
		return err
	}
	m.wake()
	return nil
}

func (m *manager) Remove(tx state.Tx, _ Origin, rm *apppb.RemoveAgent) error {
	c, err := changeable(tx, rm.GetId(), rm.GetExpectedRevision())
	if err != nil {
		return err
	}
	c.Removed = true
	c.Revision++
	if err := saveConfig(tx, c); err != nil {
		return err
	}
	m.wake()
	return nil
}

func (m *manager) Refresh(tx state.Tx, _ Origin, r *apppb.RefreshAgents) error {
	id := r.GetAgent()
	if id != "" {
		c, err := loadConfig(tx, id)
		if err != nil {
			return err
		}
		if c == nil || c.GetRemoved() {
			return &state.Rejection{Code: "not_found", Message: "no agent " + id + " on this Node"}
		}
	}
	// What an agent offers and how it signs in are asked again every time:
	// a person asked, and both can change without its program changing.
	m.a.gens.refresh(id)
	m.a.refreshSessionModels(tx, id)
	m.a.queueAccountProbe(id)
	m.a.queueLocalAccountProbe(id)
	m.mu.Lock()
	now := time.Now()
	if now.Sub(m.refreshed[id]) < refreshEvery {
		m.mu.Unlock()
		return nil
	}
	// Only those that hold others back are kept.
	for other, at := range m.refreshed {
		if now.Sub(at) >= refreshEvery {
			delete(m.refreshed, other)
		}
	}
	m.refreshed[id] = now
	m.mu.Unlock()
	m.wake()
	select {
	case m.latestPoke <- struct{}{}:
	default:
	}
	return nil
}

// stillMember says the device with key is still one of the Network's
// members, as an operation it asked must be when it starts.
func (a *App) stillMember(key []byte) bool {
	if a.Devices == nil || len(key) != 32 {
		return false
	}
	member, _ := a.Devices.Standing(hex.EncodeToString(key))
	return member
}
