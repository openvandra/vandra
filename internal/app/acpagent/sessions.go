package acpagent

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app/acp"
	"github.com/Bowl42/vandra/internal/apppb"
)

// maxCommands bounds the sessions whose commands are kept.
const maxCommands = 256

// openSession is a session open on the agent's program, as it last said.
type openSession struct {
	mcp        *mcpServer
	mode       string
	fallback   map[string]string
	requested  string
	config     map[string]string
	categories map[string]string
	used       uint64
	stopped    time.Time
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
func (o *openSessions) add(id string, setup acp.SessionSetup, fallback map[string]string) (*openSession, string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clock++
	s := &openSession{config: map[string]string{}, categories: map[string]string{}, used: o.clock}
	if was := o.m[id]; was != nil {
		s.stopped = was.stopped
		s.mcp = was.mcp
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
	s.replaceConfig(setup.ConfigOptions)
	o.m[id] = s
	return s, o.evict(id)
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
	o.m[id] = &openSession{config: map[string]string{}, categories: map[string]string{}, used: o.clock}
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
	if s := o.m[oldest]; s.mcp != nil {
		s.mcp.close()
	}
	delete(o.m, oldest)
	return oldest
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

func (o *openSessions) setConfig(id string, opts []acp.ConfigOption) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		s.replaceConfig(opts)
	}
}

// replaceConfig takes opts as the session's whole configuration, as ACP
// always sends it: a new model can offer its effort under another ID in
// the same category, and the old ID must not linger.
func (s *openSession) replaceConfig(opts []acp.ConfigOption) {
	clear(s.config)
	clear(s.categories)
	for _, c := range opts {
		s.config[c.ID] = c.Current()
		if c.Category != "" {
			s.categories[c.Category] = c.ID
		}
	}
}

// offers says the session has the config option name (an option ID or
// category), as the agent last said.
func (o *openSessions) offers(id, name string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.m[id]
	if s == nil {
		return false
	}
	_, byID := s.config[name]
	_, byCategory := s.categories[name]
	return byID || byCategory
}

// optionID resolves name (an option ID or category) to the session's
// config ID and its current value.
func (o *openSessions) optionID(id, name string) (string, string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := o.m[id]
	if s == nil {
		return name, ""
	}
	if cur, ok := s.config[name]; ok {
		return name, cur
	}
	if cid, ok := s.categories[name]; ok {
		return cid, s.config[cid]
	}
	return name, ""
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

func (o *openSessions) setMCP(id string, m *mcpServer) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if s := o.m[id]; s != nil {
		s.mcp = m
	} else {
		m.close()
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
