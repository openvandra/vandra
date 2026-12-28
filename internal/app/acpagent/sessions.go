package acpagent

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

// maxCommands bounds the sessions whose commands are kept.
const maxCommands = 256

// openSession is a session open on the agent's program, as it last said.
type openSession struct {
	mcp            *mcpServer
	mcpKey         string
	mode           string
	fallback       map[string]string
	requested      string
	config         map[string]string
	categories     map[string]string
	defaultEfforts map[string]string
	modelUncertain bool
	// kept says the config is what the process before this one last wrote down.
	kept        bool
	effortDirty bool
	namedModels bool
	used        uint64
	stopped     time.Time
	// Non-nil until the first chat after resume. An empty slice means
	// there is no complete named list to check against yet.
	pendingModels []string
}

// openSessions are those open on one program, the least recently used
// closed past maxOpen.
type openSessions struct {
	mu    sync.Mutex
	m     map[string]*openSession
	clock uint64
}

func newOpenSessions() *openSessions { return &openSessions{m: map[string]*openSession{}} }

// get is the session if open, marked used.
func (o *openSessions) get(id string) *openSession {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.m[id]
	if s != nil {
		o.clock++
		s.used = o.clock
	}
	return s
}

// add opens id as setup says, returning a session to close to stay within
// maxOpen, if any.
func (o *openSessions) add(id string, setup acp.SessionSetup, fallback map[string]string, modelOpt string, checkModel bool) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clock++
	s := &openSession{
		config:         map[string]string{},
		categories:     map[string]string{},
		defaultEfforts: map[string]string{},
		used:           o.clock,
	}
	if was := o.m[id]; was != nil {
		s.stopped = was.stopped
		s.mcp = was.mcp
		s.mcpKey = was.mcpKey
		s.effortDirty = was.effortDirty
		for k, v := range was.defaultEfforts {
			s.defaultEfforts[k] = v
		}
	}
	if setup.Modes != nil {
		s.mode = setup.Modes.CurrentModeID
		offers := func(id string) bool {
			return slices.ContainsFunc(setup.Modes.AvailableModes, func(m acp.SessionMode) bool { return m.ID == id })
		}
		for requested, alternate := range fallback {
			if !offers(requested) && offers(alternate) {
				if s.fallback == nil {
					s.fallback = make(map[string]string)
				}
				s.fallback[requested] = alternate
			}
		}
	}
	if checkModel {
		s.pendingModels = []string{}
	}
	s.replaceConfig(setup.ConfigOptions, modelOpt)
	o.m[id] = s
	return o.evict(id)
}

// reserve marks id open before what it says is known, keeping what an
// earlier open said, and returns a session to close to stay within
// maxOpen, if any.
func (o *openSessions) reserve(id string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clock++
	if s := o.m[id]; s != nil {
		s.used = o.clock
		return ""
	}
	o.m[id] = &openSession{
		config:         map[string]string{},
		categories:     map[string]string{},
		defaultEfforts: map[string]string{},
		used:           o.clock,
	}
	return o.evict(id)
}

// evict removes the least recently used session but kept, if more than
// maxOpen are open, returning it.
func (o *openSessions) evict(kept string) string {
	if len(o.m) <= maxOpen {
		return ""
	}
	oldest, at := "", ^uint64(0)
	for k, v := range o.m {
		if k != kept && v.used < at {
			oldest, at = k, v.used
		}
	}
	o.remove(oldest)
	return oldest
}

// remove forgets one open session under o.mu, leaving its native history intact.
func (o *openSessions) remove(id string) {
	if s := o.m[id]; s != nil && s.mcp != nil {
		s.mcp.close()
	}
	delete(o.m, id)
}

// stopping says whether to cancel a turn the agent began by itself in
// id: in a session open here, for a tool call always, otherwise at most
// once a second.
func (o *openSessions) stopping(id string, now time.Time, tool bool) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.m[id]
	if s == nil || !tool && now.Sub(s.stopped) < time.Second {
		return false
	}
	s.stopped = now
	return true
}

// mode is the mode the session is in, as the agent last said.
func (o *openSessions) mode(id string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		return s.mode
	}
	return ""
}

// targetMode remembers which level a fallback is standing in for before
// set_mode can trigger a current_mode_update.
func (o *openSessions) targetMode(id, mode string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		s.requested = mode
		if alt := s.fallback[mode]; alt != "" {
			return alt
		}
	}
	return mode
}

func (o *openSessions) reportedMode(id, mode string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		s.mode = mode
		if mode != "" && s.fallback[s.requested] == mode {
			return s.requested
		}
		s.requested = ""
	}
	return mode
}

// setConfig reports whether the holder needs the latest choices for a pending check.
func (o *openSessions) setConfig(id string, opts []acp.ConfigOption, modelOpt string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		s.replaceConfig(opts, modelOpt)
		return s.pendingModels != nil
	}
	return false
}

func (o *openSessions) markModelUncertain(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		s.modelUncertain = true
	}
}

// doubtKept makes a session taken over confirm its model once: what was
// written down may be older than its last switch.
func (o *openSessions) doubtKept(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil && s.kept {
		s.kept, s.modelUncertain = false, true
	}
}

func (o *openSessions) clearModelUncertain(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		s.modelUncertain = false
	}
}

func (o *openSessions) isModelUncertain(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		return s.modelUncertain
	}
	return false
}

// A failed write may have changed the agent's effort. Keep the option
// available for a retry but do not trust its pre-write value.
func (o *openSessions) forgetEffort(id, configID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		if _, offered := s.config[configID]; offered {
			s.config[configID] = ""
		}
	}
}

// Only the latest named choices can rule out a saved model. On rejection
// forget the session so a retry gets a fresh list.
func (o *openSessions) rejectResumedModel(id, model string, custom bool) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.m[id]
	if s == nil || s.pendingModels == nil {
		return false
	}
	choices := s.pendingModels
	s.pendingModels = nil
	if custom || model == "" || len(choices) == 0 || slices.Contains(choices, model) {
		return false
	}
	o.remove(id)
	return true
}

// replaceConfig takes opts as the session's whole configuration, as ACP
// always sends it: a new model can offer its effort under another ID in
// the same category, and the old ID must not linger.
func (s *openSession) replaceConfig(opts []acp.ConfigOption, modelOpt string) {
	s.namedModels = false
	collect := s.pendingModels != nil
	if collect {
		s.pendingModels = []string{}
	}
	clear(s.config)
	clear(s.categories)
	for _, c := range opts {
		s.config[c.ID] = c.Current()
		if c.Category != "" {
			s.categories[c.Category] = c.ID
		}
		if modelOpt == "" || (c.ID != modelOpt && c.Category != modelOpt) {
			continue
		}
		for _, v := range c.Options {
			if v.Value == "" {
				continue
			}
			s.namedModels = true
			if !collect {
				break
			}
			if len(s.pendingModels) == app.MaxOfferedModels {
				// A partial list cannot rule out any saved choice.
				s.pendingModels = []string{}
				collect = false
				break
			}
			s.pendingModels = append(s.pendingModels, v.Value)
		}
	}
}

// noteDefaultEffort records the effort currently active in opts as the
// default effort for the model currently active in opts, only if the session
// has not had its effort modified and no default is already recorded for that
// model. Returns (model, effort, true) when recorded.
func (o *openSessions) noteDefaultEffort(id, modelOpt, effortOpt string, opts []acp.ConfigOption) (string, string, bool) {
	if effortOpt == "" {
		return "", "", false
	}
	var model, effort string
	for _, c := range opts {
		if modelOpt != "" && (c.Category == modelOpt || c.ID == modelOpt) {
			model = c.Current()
		}
		if c.Category == effortOpt || c.ID == effortOpt {
			effort = c.Current()
		}
	}
	if effort == "" {
		return "", "", false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.m[id]
	if s == nil || s.effortDirty {
		return "", "", false
	}
	if s.defaultEfforts == nil {
		s.defaultEfforts = map[string]string{}
	}
	if _, exists := s.defaultEfforts[model]; exists {
		return "", "", false
	}
	s.defaultEfforts[model] = effort
	return model, effort, true
}

// markEffortDirty marks session id as having modified or unknown effort state,
// preventing subsequent model-switch responses from being treated as defaults.
func (o *openSessions) markEffortDirty(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		s.effortDirty = true
	}
}

func (o *openSessions) currentWithoutChoices(id, name, model string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.m[id]
	if s == nil || s.namedModels || s.modelUncertain {
		return false
	}
	_, current, _ := s.option(name)
	return model == "" || current == model
}

// defaultEffort returns the recorded default effort for model in session id.
func (o *openSessions) defaultEffort(id, model string) (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		v, ok := s.defaultEfforts[model]
		return v, ok
	}
	return "", false
}

// option resolves an ID or category against one configuration. A failed
// write clears the value but leaves the option available for a retry.
func (o *openSessions) option(id, name string) (configID, cur string, offered bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.m[id].option(name)
}

func (o *openSessions) offers(id, name string) bool {
	_, _, offered := o.option(id, name)
	return offered
}

func (o *openSessions) optionID(id, name string) (string, string) {
	configID, cur, _ := o.option(id, name)
	return configID, cur
}

func (s *openSession) option(name string) (string, string, bool) {
	if s == nil {
		return name, "", false
	}
	if cur, ok := s.config[name]; ok {
		return name, cur, true
	}
	if cid, ok := s.categories[name]; ok {
		return cid, s.config[cid], true
	}
	return name, "", false
}

// closeLater closes a session pushed out of those open, if the agent can.
func (p *proc) closeLater(id string) {
	if id == "" || !p.init.AgentCapabilities.CanClose() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		_ = p.p.CloseSession(ctx, id)
	}()
}

// commandCache keeps the commands each session last offered, which the
// agent may say before the client knows the session is its.
type commandCache struct {
	mu sync.Mutex
	m  map[string][]*apppb.Command
}

func (c *commandCache) set(id string, list []*apppb.Command) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[id]; !ok && len(c.m) >= maxCommands {
		for k := range c.m {
			delete(c.m, k)
			break
		}
	}
	c.m[id] = list
}

func (c *commandCache) get(id string) ([]*apppb.Command, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	list, ok := c.m[id]
	return list, ok
}

func commandsOf(in []acp.AvailableCommand) []*apppb.Command {
	out := make([]*apppb.Command, 0, len(in))
	for _, c := range in {
		cmd := &apppb.Command{Name: c.Name, Description: c.Description}
		if c.Input != nil {
			cmd.ArgumentHint = c.Input.Hint
		}
		out = append(out, cmd)
	}
	return out
}

func (o *openSessions) setMCP(id string, m *mcpServer, key string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		if s.mcp != nil && s.mcp != m {
			s.mcp.close()
		}
		s.mcp = m
		s.mcpKey = key
	} else {
		m.close()
	}
}

// forget drops one open session, saying whether it was open.
func (o *openSessions) forget(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, ok := o.m[id]
	o.remove(id)
	return ok
}

func (o *openSessions) drop(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		if s.mcp != nil {
			s.mcp.close()
		}
		delete(o.m, id)
	}
}

func (o *openSessions) closeMCP() {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, s := range o.m {
		if s.mcp != nil {
			s.mcp.close()
		}
	}
}
