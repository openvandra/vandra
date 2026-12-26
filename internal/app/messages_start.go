package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// started is what session_start says.
type started struct {
	Session string `json:"session"`
	// Ref is how to refer to it in what an agent writes.
	Ref string `json:"ref"`
	sent
}

// startArgs is what session_start is given.
type startArgs struct {
	ClaudeAutoMemory                                                           *string `json:"claude_auto_memory,omitempty"`
	Prompt, Title, Node, Agent, Provider, Model, Effort, From, Permission, Cwd string
	// Child is true unless given false.
	Child       *bool    `json:",omitempty"`
	Via         *viaArgs `json:",omitempty"`
	WaitSeconds *float64 `json:"wait_seconds,omitempty"`
	// chosen says the user chose its level, which may then be riskier
	// than its starter's.
	chosen bool
	// Kept is what the user kept for the agent, which the Node it starts
	// on takes only where its own defaults leave it out. Only Vandra
	// gives it: an agent's is dropped.
	Kept *keptChoiceOf `json:"kept,omitempty"`
	// fitEffort says Effort is a default's, which its model may not
	// offer: then the model's own default.
	fitEffort bool
	// reserve holds a local slot until the first ask is posted.
	reserve bool
	// explicitOwn remembers that the caller explicitly asked for provider "own".
	explicitOwn bool
}

func (a *App) startTool(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error) {
	var q apppb.CreateSession
	if err := toolRequest("session_create", args, &q); err != nil {
		return "", err
	}
	if q.GetFrom() != "" {
		return "", errors.New("session_create takes no from: to copy a session, pass its uri as copy")
	}
	if q.GetId() != "" || q.GetFork() || q.GetForkAt() != "" || q.GetView() || q.GetNativeTerminal() || q.GetTerminalPrompt() != "" {
		return "", errors.New("id, fork, fork_at, view, native_terminal, terminal_prompt are chosen by the Node for a session's agent")
	}
	if q.Parent != "" && (q.Parent != a.sessionURI(session) || !q.GetChild() && q.Child != nil) {
		return "", errors.New("parent must name the calling session and requires child")
	}
	in := startArgs{Prompt: q.GetPrompt(), Title: q.GetTitle(), Node: q.GetNode(), Agent: q.GetAgent(), Provider: q.GetProvider(),
		Model: q.GetModel(), Effort: q.GetEffort(), From: q.GetCopy(), Permission: q.GetPermission(), Cwd: q.GetCwd(),
		ClaudeAutoMemory: q.ClaudeAutoMemory, Child: q.Child, WaitSeconds: q.WaitSeconds}
	if v := q.GetVia(); v != nil {
		in.Via = &viaArgs{Node: v.GetNode(), Agent: v.GetAgent(), Provider: v.GetProvider()}
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return "", errors.New("prompt is empty")
	}
	in.Kept = nil
	// An agent's uri, as a start in the user's message gives it, names
	// the Node too.
	if strings.HasPrefix(strings.ToLower(in.Agent), "vandra:") {
		if in.Node != "" {
			return "", errors.New("the agent's uri names its node: omit node")
		}
		p, err := a.parseIn(in.Agent, uri.KindAgent)
		if err != nil {
			return "", err
		}
		in.Node, in.Agent = keywire.NodeID(p.Node).String(), p.Agent
	}
	node, err := a.nodeNamed(in.Node)
	if err != nil {
		return "", err
	}
	if in.Via != nil {
		// Named here: "this Node" is the caller's.
		via, err := a.nodeNamed(in.Via.Node)
		if err != nil {
			return "", err
		}
		in.Via.Node = via.String()
	}
	c, err := a.callerOf(ctx, session)
	if err != nil {
		return "", asRefusal(err)
	}
	_, self := a.self()
	if node == self {
		if err := a.withDefaults(ctx, c, &in); err != nil {
			return "", err
		}
		inherit(&in, c)
	}
	if in.chosen, err = a.confirmStart(ctx, ask, c, node.String(), &in); err != nil {
		return "", asRefusal(err)
	}
	// The user may have chosen another Node.
	if node, err = a.nodeNamed(in.Node); err != nil {
		return "", err
	}
	var to, agent, reserved string
	if node == self {
		agent = cmp.Or(in.Agent, c.agent)
		if withKept(&in, agent) {
			in.chosen = true
		}
		in.reserve = true
		id, err := a.startSession(ctx, c, in)
		if err != nil {
			return "", asRefusal(err)
		}
		reserved = id
		to = a.sessionURI(id)
	} else {
		if q.Parent != "" || q.GetChild() {
			return "", refused("unsupported", "parent must be on this Node")
		}
		// Another Node would not know to protect its Exit turns.
		if private, err := a.exitPrivacyOf(ctx, session); err != nil || private != "" {
			return "", cmp.Or(err, error(refused("unsupported", "a session with Exit privacy starts sessions on this Node only")))
		}
		in.Node = ""
		got, err := a.actOn(ctx, node, c, "session_create", in)
		if err != nil {
			return "", err
		}
		var s remoteStart
		if err := json.Unmarshal([]byte(got), &s); err != nil {
			return "", err
		}
		to, agent = s.Session, s.Agent
	}
	got, err := a.ask(ctx, session, sendArgs{To: to, Text: in.Prompt, Reply: true, WaitSeconds: in.WaitSeconds, started: true, reserved: reserved})
	if err != nil {
		return "", err
	}
	var s started
	if err := json.Unmarshal([]byte(got), &s.sent); err != nil {
		return "", err
	}
	s.Session = to
	s.Ref = sessionRef(to, titleOf(in.Title, in.Prompt), agent, in.Cwd, a.nodeName(node))
	return result(s)
}

// remoteStart is what another Node says of a session it started for one
// of this Node's: its agent, which that Node's defaults may have chosen.
type remoteStart struct {
	Session string `json:"session"`
	Agent   string `json:"agent"`
}

// ownProvider is the provider named to run on the agent's own sign-in.
const ownProvider = "own"

// inherit has a session started on c's Node, where in names no provider,
// run through c's provider, on c's model unless in names one. It takes
// after c only where it is of c's agent and not a copy, which keeps its
// original's. A provider or via named takes precedence: a session started
// is one of its own, not the starter's subagent.
func inherit(in *startArgs, c starter) {
	if c.provider == "" || in.Provider != "" || in.Via != nil || in.From != "" || (in.Agent != "" && in.Agent != c.agent) {
		return
	}
	in.Provider = c.provider
	if in.Model == "" {
		in.Model, in.Effort = c.model, cmp.Or(in.Effort, c.effort)
	}
}

// startSession starts a session on this Node for c, and says its id.
func (a *App) startSession(ctx context.Context, c starter, in startArgs) (string, error) {
	if strings.EqualFold(in.Provider, ownProvider) {
		in.Provider = ""
		in.explicitOwn = true
	} else if in.Provider == "" && in.Via == nil && in.From == "" {
		// The agent's own configuration cannot run: the provider it last ran
		// through stands in, if any.
		in.Provider = a.standIn(ctx, cmp.Or(in.Agent, c.agent))
	}
	if in.Via != nil {
		if in.Provider != "" {
			return "", invalid("a session answers through provider or via, not both")
		}
		bridge, err := a.viaBridge(ctx, *in.Via)
		if err != nil {
			return "", err
		}
		in.Provider, in.Via = bridge, nil
	} else if err := a.namedProvider(ctx, &in.Provider); err != nil {
		return "", err
	}
	if in.Provider != "" && in.Model == "" {
		in.Model, in.Effort = a.lastModelOn(ctx, cmp.Or(in.Agent, c.agent), in.Provider, in.Effort)
	}
	id := uri.NewID().String()
	err := a.updateFrom(ctx, c.uri, func(tx state.Tx) error { return a.startFor(tx, c, id, in) })
	if err != nil && in.reserve {
		a.slots.posted(id)
	}
	return id, err
}

// startFor makes session id as c's agent asks: within its bounds, at a
// level no riskier than c's.
func (a *App) startFor(tx state.Tx, c starter, id string, in startArgs) error {
	m := &apppb.CreateSession{ClaudeAutoMemory: in.ClaudeAutoMemory, Id: id, Title: titleOf(in.Title, in.Prompt), Agent: in.Agent, Cwd: in.Cwd, Model: in.Model, Effort: in.Effort, Provider: in.Provider}
	if in.From != "" {
		from, here, err := a.sessionOn(in.From)
		if err != nil {
			return err
		}
		if !here {
			return &state.Rejection{Code: "unsupported", Message: "from must be a session on the Node the new one starts on"}
		}
		src, err := loadSession(tx, from.Session.String())
		if err != nil {
			return err
		}
		if in.Cwd != "" {
			return invalid("a session continued from another keeps its directory: omit cwd")
		}
		if in.Agent != "" && in.Agent != src.GetAgent() {
			return invalid("a session continued from another keeps its agent " + src.GetAgent())
		}
		if a.supportsAgentAccounts(src.GetAgent()) {
			if (in.explicitOwn && src.GetProvider() != "") || (in.Provider != "" && in.Provider != src.GetProvider()) {
				return invalid("copying a session must keep its original account")
			}
			m.Provider = src.GetProvider()
		}
		m.Copy, m.Agent = src.GetId(), src.GetAgent()
	}
	if m.Agent == "" {
		m.Agent = c.agent
	}
	if in.fitEffort && !a.hasEffort(tx, m.Agent, m.Provider, m.Model, m.Effort) {
		m.Effort = ""
	}
	agent := a.agent(m.Agent)
	if agent == nil {
		return &state.Rejection{Code: "unavailable", Message: "no agent " + m.Agent + " on this Node; it has " + strings.Join(a.agentIDs(), ", ")}
	}
	m.Permission = in.Permission
	if m.Permission == "" {
		m.Permission = startLevel(agent, c.limit)
	} else if !hasLevel(agent, m.Permission) {
		return noLevel(m.Agent, agent, m.Permission)
	}
	if risk(agent, m.Permission) > c.limit && !in.chosen {
		return &state.Rejection{Code: "forbidden", Message: "a started session runs at no riskier a level than its starter's"}
	}
	if m.Copy != "" {
		// A copy takes its agent and directory from the original.
		m.Agent = ""
	} else if m.Cwd == "" {
		// The starter's directory, if on this Node; else the Node's own
		// for sessions outside projects.
		m.Cwd = c.cwd
	}
	// Whatever starts it, child or not, it protects its Exit turns as
	// much as the session that started it.
	if from, here, err := a.sessionOn(c.uri); err == nil && here {
		starter, err := loadSession(tx, from.Session.String())
		if err != nil {
			return err
		}
		if starter.ExitPrivacy != "" {
			m.ExitPrivacy = &starter.ExitPrivacy
		}
	}
	parent := ""
	if in.Child == nil || *in.Child {
		_, here, err := a.sessionOn(c.uri)
		if err != nil {
			return err
		}
		if here {
			parent = c.uri
		} else if in.Child != nil {
			return &state.Rejection{Code: "unsupported", Message: "parent must be on this Node"}
		}
	}
	if err := a.activeSlot(tx, id, in.reserve); err != nil {
		return err
	}
	if err := a.createChild(tx, m, parent, in.explicitOwn); err != nil {
		return err
	}
	s, err := loadSession(tx, id)
	if err != nil {
		return err
	}
	// Depth records starts even when the new session is independent.
	s.Depth = childDepth(c.depth)
	if parent != "" {
		a.children.note(c.uri, id)
	} else if err := a.writeStarter(tx, id, c); err != nil {
		return err
	}
	return saveSession(tx, s)
}

// namedProvider turns the name of one of the Node's providers, or its id,
// into its id.
func (a *App) namedProvider(ctx context.Context, name *string) error {
	if *name == "" {
		return nil
	}
	var id string
	var names []string
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) != nil {
			return
		}
		if p.GetId() == *name || strings.EqualFold(p.GetName(), *name) {
			id = p.GetId()
		}
		names = append(names, p.GetName())
	}); err != nil {
		return err
	}
	switch {
	case id != "":
		*name = id
		return nil
	case len(names) == 0:
		return invalid("the user has no providers: omit provider")
	}
	slices.Sort(names)
	return invalid("no provider " + *name + "; there are " + strings.Join(names, ", "))
}

// standIn is the provider that stands in for agent's own configuration,
// if that is signed out or turned off; none otherwise.
func (a *App) standIn(ctx context.Context, agent string) string {
	var provider string
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		off, err := ownOff(tx, agent)
		if err != nil {
			return err
		}
		row, err := loadAgent(tx, agent)
		if err != nil || !off && row.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT {
			return err
		}
		provider, _, err = a.standInFor(tx, agent)
		return err
	})
	return provider
}

// lastModelOn is the model, and its effort unless one is given, of the
// session last started through provider with agent; none
// if there is none, for chooseModel to name one.
func (a *App) lastModelOn(ctx context.Context, agent, provider, effort string) (string, string) {
	var model, last string
	var at int64
	_ = a.eachEntity(ctx, sessions, func(b []byte) {
		s := &apppb.Session{}
		if proto.Unmarshal(b, s) != nil || s.GetProvider() != provider || s.GetModel() == "" ||
			(agent != "" && s.GetAgent() != agent) || s.GetCreatedMs() < at {
			return
		}
		model, last, at = s.GetModel(), s.GetEffort(), s.GetCreatedMs()
	})
	return model, cmp.Or(effort, last)
}

// risk is how risky level is among agent's, Dangerous above them all;
// the default if empty.
func risk(agent Agent, level string) apppb.PermissionRisk {
	levels := agent.Permissions()
	if len(levels) == 0 {
		return apppb.PermissionRisk_PERMISSION_RISK_UNSPECIFIED
	}
	if level == dangerous {
		return dangerousRisk
	}
	if level == "" {
		level = defaultLevel(agent)
	}
	for _, l := range levels {
		if l.GetId() == level {
			return l.GetRisk()
		}
	}
	return apppb.PermissionRisk_PERMISSION_RISK_FULL
}

// startLevel is the level a session starts at when none is asked for:
// as near its starter's as its agent has, the riskiest of its agent's
// levels within limit (the last listed of equals, as levels run from
// least to most risky), else its safest.
func startLevel(agent Agent, limit apppb.PermissionRisk) string {
	best, r := "", apppb.PermissionRisk_PERMISSION_RISK_UNSPECIFIED
	for _, l := range agent.Permissions() {
		if l.GetRisk() <= limit && l.GetRisk() >= r {
			best, r = l.GetId(), l.GetRisk()
		}
	}
	return cmp.Or(best, safest(agent))
}

// safest is agent's least risky level.
func safest(agent Agent) string {
	best := ""
	r := apppb.PermissionRisk_PERMISSION_RISK_FULL + 1
	for _, l := range agent.Permissions() {
		if l.GetRisk() < r {
			best, r = l.GetId(), l.GetRisk()
		}
	}
	return best
}

// titleOf names a started session as its starter did or, if it did not,
// after the first line of its prompt, cut short as a past session's title.
func titleOf(title, prompt string) string {
	return cmp.Or(TranscriptTitle(title), TranscriptTitle(prompt))
}

func (a *App) stopTool(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error) {
	var q apppb.CancelTurn
	if err := toolRequest("turn_cancel", args, &q); err != nil {
		return "", err
	}
	in := stopArgs{Session: q.GetSessionId()}
	target, here, err := a.sessionOn(in.Session)
	if err != nil {
		return "", err
	}
	c, err := a.callerOf(ctx, session)
	if err != nil {
		return "", err
	}
	return a.withConsent(ctx, ask, c, "turn_cancel", target, "stop the running turn of", "", in, func(c starter) (string, error) {
		if !here {
			return a.actOn(ctx, keywire.NodeID(target.Node), c, "turn_cancel", in)
		}
		was, err := a.stopSession(ctx, c, target.Session.String())
		if err != nil {
			return "", err
		}
		return result(map[string]string{"previous_status": was})
	})
}

type stopArgs struct{ Session string }

type archiveArgs struct {
	Session string
	Cascade bool
}

func (a *App) archiveTool(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error) {
	var q apppb.ArchiveSession
	if err := toolRequest("session_archive", args, &q); err != nil {
		return "", err
	}
	in := archiveArgs{Session: a.ownURI(q.GetSessionId()), Cascade: q.GetCascade()}
	target, here, err := a.sessionOn(in.Session)
	if err != nil {
		return "", err
	}
	c, err := a.callerOf(ctx, session)
	if err != nil {
		return "", err
	}
	after := ""
	if in.Cascade {
		after = " and its idle descendants"
	}
	return a.withConsent(ctx, ask, c, "session_archive", target, "archive", after, in, func(c starter) (string, error) {
		var out *apppb.ArchiveResult
		var err error
		if here {
			out, err = a.archiveSession(ctx, c, target.Session.String(), in.Cascade)
		} else {
			var answer string
			answer, err = a.actOn(ctx, keywire.NodeID(target.Node), c, "session_archive", in)
			if err == nil {
				out = &apppb.ArchiveResult{}
				err = json.Unmarshal([]byte(answer), out)
			}
		}
		if err != nil {
			return "", err
		}
		b, err := marshalArchive(out)
		return string(b), err
	})
}

// ownURI is u, a session's URI or the bare id of one of this Node's
// sessions, as a URI.
func (a *App) ownURI(u string) string {
	if validID(u) {
		return a.sessionURI(u)
	}
	return u
}

func (a *App) archiveSession(ctx context.Context, caller starter, id string, cascade bool) (*apppb.ArchiveResult, error) {
	request := archiveRequest{id: id, cascade: cascade, caller: &caller}
	return a.archive(withActor(ctx, sessionEventActor(caller.uri)), &request)
}

func (a *App) unarchiveTool(ctx context.Context, session string, ask asker, args json.RawMessage) (string, error) {
	var q apppb.UnarchiveSession
	if err := toolRequest("session_unarchive", args, &q); err != nil {
		return "", err
	}
	in := stopArgs{Session: a.ownURI(q.GetSessionId())}
	target, here, err := a.sessionOn(in.Session)
	if err != nil {
		return "", err
	}
	c, err := a.callerOf(ctx, session)
	if err != nil {
		return "", err
	}
	return a.withConsent(ctx, ask, c, "session_unarchive", target, "unarchive", "", in, func(c starter) (string, error) {
		if !here {
			return a.actOn(ctx, keywire.NodeID(target.Node), c, "session_unarchive", in)
		}
		if err := a.unarchiveSession(ctx, c, target.Session.String()); err != nil {
			return "", err
		}
		return result(map[string]string{"status": "listed"})
	})
}

// unarchiveSession lists session id of this Node again for c: one c
// started, or one started under it, or any the user let it.
func (a *App) unarchiveSession(ctx context.Context, c starter, id string) error {
	return a.updateFrom(ctx, c.uri, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		if !a.mayActOn(tx, c, s) && !a.startedRemotely(tx, c, s) {
			return notStartedRefusal("unarchives only those it started")
		}
		return a.unarchive(tx, &apppb.UnarchiveSession{SessionId: id})
	})
}

// stopSession stops the running turn of session id of this Node for c,
// and says whether it was working.
func (a *App) stopSession(ctx context.Context, c starter, id string) (string, error) {
	var was string
	err := a.updateFrom(ctx, c.uri, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		if !a.mayActOn(tx, c, s) && !a.startedRemotely(tx, c, s) {
			return notStartedRefusal("stops only those it started")
		}
		was = "idle"
		if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
			was = "working"
			return a.cancel(tx, &apppb.CancelTurn{SessionId: s.GetId()})
		}
		return nil
	})
	return was, err
}
