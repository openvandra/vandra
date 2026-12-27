package app

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/agentcatalog"
	"github.com/openvandra/vandra/internal/app/internal/agentfind"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// launched is what the manager started an agent's generation from.
type launched struct {
	installation, path, fingerprint string
}

// reconcile brings the agents a Node runs in line with their rows and the
// programs found: it adds the automatic catalog agents found and the
// agents given, starts a generation for each enabled agent whose program
// is new or changed, and withdraws those no longer to run.
func (m *manager) reconcile(ctx context.Context) {
	m.reconciling.Lock()
	defer m.reconciling.Unlock()
	configs, err := m.configs(ctx)
	if err != nil {
		return
	}
	given := m.givenRows(configs)
	found := m.look(ctx, slices.Concat(configs, given))
	if ctx.Err() != nil {
		return
	}
	if added, err := m.addFound(ctx, configs, given, found); err != nil {
		return
	} else if added {
		if configs, err = m.configs(ctx); err != nil {
			return
		}
	}
	problems := map[string]string{}
	wanted := map[string]bool{}
	for _, c := range configs {
		if c.GetRemoved() || !c.GetEnabled() {
			continue
		}
		wanted[c.GetId()] = true
		if m.changed(c.GetId(), found[c.GetId()]) {
			m.mu.Lock()
			if p := m.problems[c.GetId()]; p != "" {
				problems[c.GetId()] = p
			}
			m.mu.Unlock()
			continue
		}
		if p := m.run(ctx, c, found[c.GetId()]); p != "" {
			problems[c.GetId()] = p
		}
	}
	m.mu.Lock()
	var gone []string
	for id := range m.launched {
		if !wanted[id] {
			gone = append(gone, id)
			delete(m.launched, id)
		}
	}
	m.found = found
	m.problems = problems
	m.mu.Unlock()
	for _, id := range gone {
		m.a.withdrawAgent(ctx, id)
	}
	_ = m.publishFound(ctx, found, problems)
}

func (m *manager) configs(ctx context.Context) ([]*apppb.AgentConfig, error) {
	var configs []*apppb.AgentConfig
	err := m.a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		configs, err = loadConfigs(tx)
		return err
	})
	return configs, err
}

// look finds the programs of every agent not removed, and of the
// automatic catalog agents and given agents not added yet.
func (m *manager) look(ctx context.Context, configs []*apppb.AgentConfig) map[string][]agentfind.Observation {
	queries := map[string]agentfind.Query{}
	has := map[string]bool{}
	for _, c := range configs {
		has[c.GetId()] = true
		if c.GetRemoved() {
			continue
		}
		queries[c.GetId()] = m.query(c)
	}
	for _, r := range m.catalog {
		if m.automatic && m.automaticRecipe(r) && !has[r.ID] {
			queries[r.ID] = m.recipeQuery(r.ID, r)
		}
	}
	found := map[string][]agentfind.Observation{}
	m.mu.Lock()
	last := m.found
	m.mu.Unlock()
	given := map[string]bool{}
	for _, c := range configs {
		given[c.GetId()] = c.GetPath() != ""
	}
	for id, q := range queries {
		if m.changed(id, last[id]) {
			found[id] = last[id]
			continue
		}
		var obs []agentfind.Observation
		var err error
		if given[id] && m.observe != nil {
			var o agentfind.Observation
			if o, err = m.observe(ctx, q); err == nil {
				obs = []agentfind.Observation{o}
			}
		} else {
			obs, err = m.find(ctx, q)
		}
		if err != nil {
			obs = last[id]
		}
		found[id] = obs
	}
	return found
}

// query is what to look for to run c.
func (m *manager) query(c *apppb.AgentConfig) agentfind.Query {
	q := agentfind.Query{Agent: c.GetId()}
	if custom := c.GetCustom(); custom != nil {
		if filepath.IsAbs(custom.GetExecutable()) {
			q.Chosen = custom.GetExecutable()
		} else {
			q.Names = []string{custom.GetExecutable()}
		}
	} else if r, ok := m.recipe(c.GetRecipe()); ok {
		q = m.recipeQuery(c.GetId(), r)
	}
	if c.GetPath() != "" {
		// The person's path alone, which nothing replaces.
		q.Chosen, q.Names = c.GetPath(), nil
		return q
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.GetInstallation() != "" {
		for _, o := range m.found[c.GetId()] {
			if o.Installation.GetId() == c.GetInstallation() {
				q.Chosen = o.Installation.GetPath()
			}
		}
	}
	q.Previous = m.launched[c.GetId()].path
	return q
}

// givenRows are the rows of the agents given that have none yet: a
// removed one keeps its row, so it is never added again by itself.
func (m *manager) givenRows(configs []*apppb.AgentConfig) []*apppb.AgentConfig {
	has := map[string]bool{}
	for _, c := range configs {
		has[c.GetId()] = true
	}
	var add []*apppb.AgentConfig
	now := time.Now().UnixMilli()
	for _, g := range m.given {
		if has[g.ID] {
			continue
		}
		has[g.ID] = true
		c := &apppb.AgentConfig{Id: g.ID, Name: g.ID, Enabled: true, Revision: 1, AddedMs: now}
		if g.Recipe != "" {
			r, ok := m.recipe(g.Recipe)
			if !ok {
				slog.Warn("no recipe for a given agent", "agent", g.ID, "recipe", g.Recipe)
				continue
			}
			c.Name, c.Source = r.Name, &apppb.AgentConfig_Recipe{Recipe: r.ID}
		} else {
			c.Source = &apppb.AgentConfig_Custom{Custom: &apppb.CustomAgent{Executable: g.Argv[0], Args: g.Argv[1:], Acp: g.ACP}}
		}
		if g.Name != "" {
			c.Name = g.Name
		}
		add = append(add, c)
	}
	return add
}

// recipeQuery is what to look for to find agent's programs as r says.
func (m *manager) recipeQuery(agent string, r agentcatalog.Recipe) agentfind.Query {
	return agentfind.Query{Agent: agent, Names: r.Names, Dirs: m.recipeDirs(r), Native: m.recipeNative(r), Selects: r.Selects(), LocateOnly: r.LocateOnly}
}

// recipeDirs are the directories r's programs are found in beyond the
// search paths.
func (m *manager) recipeDirs(r agentcatalog.Recipe) []string {
	if m.dirs == nil {
		return nil
	}
	return m.dirs(r)
}

// recipeNative are the file patterns r's native installer puts its
// programs at.
func (m *manager) recipeNative(r agentcatalog.Recipe) []string {
	if m.native == nil {
		return nil
	}
	return m.native(r)
}

// addFound adds the agents given and the automatic catalog agents found
// installed, each unless it has a row: a removed one keeps its row, so it
// is never added again by itself.
func (m *manager) addFound(ctx context.Context, configs, given []*apppb.AgentConfig, found map[string][]agentfind.Observation) (bool, error) {
	has := map[string]bool{}
	for _, c := range slices.Concat(configs, given) {
		has[c.GetId()] = true
	}
	add := given
	now := time.Now().UnixMilli()
	for _, r := range m.catalog {
		if !m.automatic || !m.automaticRecipe(r) || has[r.ID] || choose(nil, found[r.ID]) == nil {
			continue
		}
		add = append(add, &apppb.AgentConfig{Id: r.ID, Name: r.Name, Source: &apppb.AgentConfig_Recipe{Recipe: r.ID}, Enabled: true, Revision: 1, AddedMs: now})
	}
	if len(add) == 0 {
		return false, nil
	}
	err := m.a.srv.Update(ctx, func(tx state.Tx) error {
		for _, c := range add {
			// Added by a command meanwhile: that one stands.
			if cur, err := loadConfig(tx, c.GetId()); err != nil || cur != nil {
				if err != nil {
					return err
				}
				continue
			}
			if err := saveConfig(tx, c); err != nil {
				return err
			}
		}
		return nil
	})
	return true, err
}

// choose is the program to run of those found: the one c chose, if
// available, or else the first available; nil if none.
func choose(c *apppb.AgentConfig, found []agentfind.Observation) *agentfind.Observation {
	for i, o := range found {
		if o.Installation.GetAvailability() != apppb.AgentAvailability_AGENT_AVAILABILITY_AVAILABLE {
			continue
		}
		switch {
		case c.GetPath() != "":
			if o.Installation.GetFound() == apppb.AgentFound_AGENT_FOUND_CHOSEN && o.Installation.GetPath() == c.GetPath() {
				return &found[i]
			}
		case c.GetInstallation() == "" || o.Installation.GetId() == c.GetInstallation():
			return &found[i]
		}
	}
	return nil
}

// run has c running from the program to choose of found, starting a new
// generation if it runs none or another program; it returns why it could
// not, if it could not.
func (m *manager) run(ctx context.Context, c *apppb.AgentConfig, found []agentfind.Observation) string {
	id := c.GetId()
	if gen := m.a.gens.currentOf(id); gen != nil && !gen.owned {
		// Offered by the Node itself: not the manager's to replace.
		return ""
	}
	pick := choose(c, found)
	m.mu.Lock()
	was, running := m.launched[id]
	m.mu.Unlock()
	if pick == nil {
		if running {
			m.mu.Lock()
			delete(m.launched, id)
			m.mu.Unlock()
			m.a.withdrawAgent(ctx, id)
		}
		if c.GetInstallation() != "" || c.GetPath() != "" {
			return "the program chosen for it is not available"
		}
		return "it is not installed"
	}
	if c.GetPath() != "" && c.GetInstallation() != pick.Installation.GetId() {
		m.holdChosen(ctx, c, pick.Installation.GetId())
	}
	// Different installation paths can resolve to the same program file.
	if gen := m.a.gens.currentOf(id); running && gen != nil &&
		was.installation == pick.Installation.GetId() && was.fingerprint == pick.Fingerprint {
		if gen.Name != c.GetName() {
			m.a.gens.rename(id, c.GetName())
			_ = m.a.publishAgents(ctx)
		}
		return ""
	}
	l := AgentLaunch{ID: id, Name: c.GetName(), Program: pick.Installation.GetPath(), Version: pick.Installation.GetVersion(), Dir: m.a.DataDir}
	if rt := pick.Installation.GetRuntime(); rt != "" {
		l.Path = []string{filepath.Dir(rt)}
	}
	if custom := c.GetCustom(); custom != nil {
		l.Argv = append([]string{pick.Installation.GetPath()}, custom.GetArgs()...)
		l.ACP = custom.GetAcp()
	} else if r, ok := m.recipe(c.GetRecipe()); ok {
		l.Plugin = r.Plugin
	} else {
		return "its recipe is not in this Node's catalog"
	}
	g := m.a.gens
	g.mu.Lock()
	g.launching = id
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.launching = ""
		g.mu.Unlock()
	}()
	start, cancel := context.WithTimeout(ctx, launchTimeout)
	agent, err := m.launch(start, l)
	cancel()
	if err != nil {
		slog.Warn("agent not started", "agent", id, "error", err)
		return "it did not start: " + truncate(err.Error(), maxModelText)
	}
	m.mu.Lock()
	m.launched[id] = launched{installation: pick.Installation.GetId(), path: pick.Installation.GetPath(), fingerprint: pick.Fingerprint}
	m.mu.Unlock()
	m.a.offerAgent(ctx, Offered{ID: id, Name: c.GetName(), Agent: agent, searchPath: l.Path}, pick.Installation.GetId(), true)
	return ""
}

// publishFound writes "agent-installations": what was found for each
// agent looked for, and why one could not run.
func (m *manager) publishFound(ctx context.Context, found map[string][]agentfind.Observation, problems map[string]string) error {
	now := time.Now().UnixMilli()
	m.mu.Lock()
	gone := m.published
	m.published = map[string]bool{}
	for id := range found {
		m.published[id] = true
		delete(gone, id)
	}
	latest := m.latest
	m.mu.Unlock()
	return m.a.srv.Update(ctx, func(tx state.Tx) error {
		for id, obs := range found {
			// An agent not added is looked for as its recipe.
			recipe := id
			if c, err := loadConfig(tx, id); err != nil {
				return err
			} else if c != nil {
				recipe = c.GetRecipe()
			}
			row := &apppb.AgentInstallations{CheckedMs: now, Problem: problems[id]}
			for _, o := range obs {
				inst := proto.Clone(o.Installation).(*apppb.AgentInstallation)
				// Whether it is newer is against the version found now:
				// an update since the release was learned has caught up.
				if l := latest[id][inst.GetId()]; l != nil {
					l = proto.Clone(l).(*apppb.AgentLatest)
					if l.GetVersion() != "" {
						l.Newer = m.newer(inst.GetVersion(), l.GetVersion())
					}
					inst.Latest = l
				}
				if err := m.updatable(recipe, inst); err != nil {
					inst.UpdateProblem = err.Error()
					if rej := (*state.Rejection)(nil); errors.As(err, &rej) {
						inst.UpdateProblem = rej.Message
					}
				} else {
					inst.Updatable = true
				}
				row.Candidates = append(row.Candidates, inst)
			}
			var prev apppb.AgentInstallations
			if old, ok, err := tx.Get(agentInstallations, id); err != nil {
				return err
			} else if ok {
				_ = proto.Unmarshal(old, &prev)
			}
			hadNewer := map[string]bool{}
			for _, inst := range prev.GetCandidates() {
				if l := inst.GetLatest(); l.GetNewer() && l.GetVersion() != "" {
					hadNewer[l.GetVersion()] = true
				}
			}
			if err := putProto(tx, agentInstallations, id, row); err != nil {
				return err
			}
			for _, inst := range row.GetCandidates() {
				if l := inst.GetLatest(); l.GetNewer() && l.GetVersion() != "" && !hadNewer[l.GetVersion()] {
					hadNewer[l.GetVersion()] = true
					if err := m.a.agentVersionAvailable(tx, id, l.GetVersion()); err != nil {
						return err
					}
				}
			}
		}
		for id := range gone {
			if err := tx.Delete(agentInstallations, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// publishCatalog writes "agent-catalog" from the catalog.
func (m *manager) publishCatalog(ctx context.Context) error {
	return m.a.srv.Update(ctx, func(tx state.Tx) error {
		for _, r := range m.catalog {
			row := r.Proto()
			row.Automatic = r.Automatic
			if err := putProto(tx, agentCatalog, r.ID, row); err != nil {
				return err
			}
		}
		return nil
	})
}

// holdChosen has c's row name, as its installation, the id of the program
// at the path the person gave: what the person chose, so no revision.
func (m *manager) holdChosen(ctx context.Context, c *apppb.AgentConfig, id string) {
	_ = m.a.srv.Update(ctx, func(tx state.Tx) error {
		cur, err := loadConfig(tx, c.GetId())
		if err != nil || cur == nil || cur.GetPath() != c.GetPath() {
			return err
		}
		cur.Installation = id
		return saveConfig(tx, cur)
	})
}

// ACP is installed automatically only after the Network chooses it. Once
// added its lazy plugin stays available to reopen its own conversations.
func (m *manager) automaticRecipe(r agentcatalog.Recipe) bool {
	return r.Automatic && (r.ID != "agy-acp" || m.a.antigravityACP.Load())
}
