package app

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	maxTitle   = 200
	maxPrompt  = 64 << 10
	maxMessage = 4 << 10
	// maxItemID bounds an item id a command names.
	maxItemID = 256
)

func (a *App) commands() map[string]state.CommandHandler {
	all := map[string]state.CommandHandler{
		"session.create":            a.createSessionCmd,
		"session.createWithFiles":   a.createSessionWithFilesCmd,
		"session.startFlow":         peerHandler(a.startFlow),
		"session.send":              a.sendCmd,
		"session.translation":       a.translationCommand,
		"queue.translate":           peerHandler(a.resolveTranslation),
		"node.compactPolicy":        a.compactPolicyCmd,
		"session.compactPolicy":     a.readCompactPolicy,
		"session.compact":           a.compactCmd,
		"turn.cancel":               handler(a.cancel),
		"process.stop":              a.stopProcess,
		"process.start":             handler(a.startProcess),
		"session.rewind":            handler(a.rewind),
		"session.retry":             handler(a.retrySession),
		"session.watch":             a.watchCmd,
		"session.unwatch":           handler(a.unwatch),
		"session.resumeAtReset":     handler(a.resumeAtReset),
		"request.answer":            a.answerRequest,
		"request.secret":            a.openSecretRequestCmd,
		"request.answerSecret":      peerHandler(a.answerSecret),
		promptAnswerCommand:         a.answerPrompt,
		"session.takeOver":          handler(a.takeOver),
		"project.refreshHistory":    handler(a.refreshHistory),
		"queue.remove":              a.unqueueCmd,
		"queue.edit":                peerHandler(a.editQueued),
		"queue.reorder":             a.reorderCmd,
		"session.unarchive":         handler(a.unarchive),
		"file.prepare":              handler(a.prepareShown),
		"voice.save":                peerHandler(a.saveVoice),
		"voice.remove":              peerHandler(a.removeVoice),
		"provider.save":             handler(a.saveProvider),
		"provider.delete":           handler(a.deleteProvider),
		skillDeleteCommand:          handler(a.deleteSkill),
		skillSettingsSaveCommand:    handler(a.saveSkillSettings),
		projectSetSkillOverridesCmd: handler(a.setProjectSkillOverrides),
		"device.revoke":             peerHandler(a.revokeDevice),
		"device.keep":               peerHandler(a.keepDevice),
		"device.rename":             peerHandler(a.renameDevice),
		"pairing.answer":            peerHandler(a.answerPairing),
		"project.add":               handler(a.addProject),
		"project.remove":            handler(a.removeProject),
		"node.setPriceSource":       handler(a.setPriceSource),
		"node.setPriceReference":    handler(a.setPriceReference),
		"node.setScratch":           handler(a.setScratch),
		"agent.setOwn":              handler(a.setAgentOwn),
		"node.setMemoryPolicy":      handler(a.setMemoryPolicy),
		"node.setStart":             handler(a.setStartSettings),
		"childDefaults.save":        peerHandler(a.saveChildDefaults),
		"project.setChildDefaults":  peerHandler(a.setProjectDefaults),
		"token.create":              a.createToken,
		"token.revoke":              a.revokeToken,
	}
	maps.Copy(all, a.manageCommands())
	return all
}

// handler decodes a command's payload as M.
func handler[M any, PM interface {
	*M
	proto.Message
}](fn func(tx state.Tx, m PM) error) state.CommandHandler {
	return func(_ context.Context, c state.Call) error {
		m := PM(new(M))
		if err := proto.Unmarshal(c.Payload, m); err != nil {
			return invalid("malformed payload")
		}
		return fn(c.Tx, m)
	}
}

// peerHandler is handler for commands that depend on who submits them.
func peerHandler[M any, PM interface {
	*M
	proto.Message
}](fn func(tx state.Tx, peer keywire.Peer, m PM) error) state.CommandHandler {
	return func(_ context.Context, c state.Call) error {
		m := PM(new(M))
		if err := proto.Unmarshal(c.Payload, m); err != nil {
			return invalid("malformed payload")
		}
		return fn(c.Tx, c.Peer, m)
	}
}

func invalid(msg string) error { return &state.Rejection{Code: "invalid", Message: msg} }

func (a *App) sendCmd(ctx context.Context, c state.Call) error {
	m := &apppb.SendMessage{}
	if err := proto.Unmarshal(c.Payload, m); err != nil {
		return invalid("malformed payload")
	}
	// A slash command passed through as text could still be run by the agent.
	if t, ok := tokenFrom(ctx, c.Peer); ok && t.GetLevel() < apppb.TokenLevel_TOKEN_LEVEL_CONTROL {
		if words := strings.Fields(m.GetText()); len(words) > 0 && words[0] == "/compact" {
			return &state.Rejection{Code: "forbidden", Message: "compacting a session requires a control token"}
		}
	}
	return a.sendOwn(c.Tx, c.Peer, viaToken(ctx, c.Peer), m)
}

func (a *App) createSessionCmd(ctx context.Context, c state.Call) error {
	m := &apppb.CreateSession{}
	if err := proto.Unmarshal(c.Payload, m); err != nil {
		return invalid("malformed payload")
	}
	return a.createAndSend(ctx, c, m, nil)
}

func (a *App) createSessionWithFilesCmd(ctx context.Context, c state.Call) error {
	m := &apppb.CreateSessionWithFiles{}
	if err := proto.Unmarshal(c.Payload, m); err != nil {
		return invalid("malformed payload")
	}
	if m.GetSession() == nil || len(m.GetAttachments()) == 0 {
		return invalid("session and attachments are required")
	}
	return a.createAndSend(ctx, c, m.GetSession(), m.GetAttachments())
}

// createAndSend creates the session m asks for and, in the same
// transaction, sends it its prompt with files as its first message, so
// that a caller gone before the answer leaves both or neither.
func (a *App) createAndSend(ctx context.Context, c state.Call, m *apppb.CreateSession, files []*apppb.Attachment) error {
	if m.GetNode() != "" || m.Child != nil || m.GetVia() != nil || m.WaitSeconds != nil {
		return invalid("node, child, via and wait_seconds are for sessions' agents")
	}
	if m.ExitPrivacy != nil && !device(c.Peer) {
		return forbidden()
	}
	if m.GetNativeTerminal() && !a.terminalDevice(c.Peer) {
		return terminalForbidden()
	}
	if m.GetId() == "" {
		m.Id = uri.NewID().String()
	}
	parent := m.GetParent()
	var parentDepth uint32
	var parentLimit apppb.PermissionRisk
	if parent != "" {
		if m.GetNativeTerminal() {
			return invalid("a native terminal session cannot have a parent")
		}
		if strings.TrimSpace(m.GetPrompt()) == "" {
			return invalid("a parented session requires a prompt")
		}
		p, here, err := a.sessionOn(parent)
		if err != nil {
			return err
		}
		if !here {
			return &state.Rejection{Code: "unsupported", Message: "parent must be a session on this Node"}
		}
		parent = p.String()
		if p.Session.String() == m.GetId() {
			return parentCycle()
		}
		parentSess, err := loadSession(c.Tx, p.Session.String())
		if err != nil {
			return err
		}
		parentAgent := a.agent(parentSess.GetAgent())
		if parentAgent == nil {
			return &state.Rejection{Code: "unavailable", Message: "agent " + parentSess.GetAgent() + " is not available on this Node"}
		}
		parentDepth = parentSess.GetDepth()
		if len(parentAgent.Permissions()) > 0 {
			parentLimit = capLimit(risk(parentAgent, parentSess.GetPermission()))
			if m.GetPermission() == "" && m.GetAgent() != "" {
				if childAgent := a.agent(m.GetAgent()); childAgent != nil {
					m.Permission = startLevel(childAgent, parentLimit)
				}
			}
		}
	}
	if (m.GetPrompt() != "" || len(files) > 0) && m.GetNativeTerminal() {
		return invalid("use terminal_prompt for native terminal sessions")
	}
	if err := a.createChild(c.Tx, m, parent, false); err != nil {
		return err
	}
	if parent != "" {
		s, err := loadSession(c.Tx, m.GetId())
		if err != nil {
			return err
		}
		if parentLimit != apppb.PermissionRisk_PERMISSION_RISK_UNSPECIFIED && risk(a.agent(s.GetAgent()), s.GetPermission()) > parentLimit {
			return &state.Rejection{Code: "forbidden", Message: "a started session runs at no riskier a level than its starter's"}
		}
		s.Depth = childDepth(parentDepth)
		if err := saveSession(c.Tx, s); err != nil {
			return err
		}
	}
	if m.GetPrompt() != "" || len(files) > 0 {
		if err := a.sendOwn(c.Tx, c.Peer, viaToken(ctx, c.Peer), &apppb.SendMessage{SessionId: m.GetId(), Text: m.GetPrompt(), Attachments: files}); err != nil {
			return err
		}
	}
	if parent != "" {
		a.children.note(parent, m.GetId())
	}
	out, err := proto.Marshal(&apppb.CreatedSession{Id: m.GetId(), Uri: a.sessionURI(m.GetId())})
	if err != nil {
		return err
	}
	return setCallResult(c, out)
}

func (a *App) create(tx state.Tx, m *apppb.CreateSession) error {
	return a.createChild(tx, m, "", false)
}

// createChild creates the session m asks for, started by the session
// whose URI is parent, if one. When explicitOwn is true, an empty provider
// keeps the agent's default login rather than inheriting parent's account.
func (a *App) createChild(tx state.Tx, m *apppb.CreateSession, parent string, explicitOwn bool) error {
	if a.Witness {
		return &state.Rejection{Code: "unavailable", Message: "this Node is a witness: it hosts no sessions"}
	}
	if parent != "" {
		if _, err := a.walkParents(tx, m.GetId(), parent, ""); err != nil {
			return err
		}
		if err := a.childSlot(tx, parent, m.GetId()); err != nil {
			return err
		}
	}
	if m.GetFrom() == "" && m.GetCopy() == "" {
		mode, err := loadAntigravity(tx)
		if err != nil {
			return err
		}
		if antigravityOff(m.GetAgent(), usesACP(mode)) {
			return &state.Rejection{Code: "unavailable", Message: "Antigravity uses the other mode for new conversations"}
		}
	}
	if !validID(m.GetId()) {
		return invalid("session id must be 26 lowercase base32 characters")
	}
	if len(m.GetTitle()) > maxTitle {
		return invalid("title must be at most 200 bytes")
	}
	prompt := m.GetTerminalPrompt()
	if prompt != "" && (!m.GetNativeTerminal() || len(prompt) > maxPrompt || strings.IndexByte(prompt, 0) >= 0 || strings.TrimSpace(prompt) == "") {
		return invalid("invalid initial terminal prompt")
	}
	s := &apppb.Session{
		Id:        m.GetId(),
		Title:     m.GetTitle(),
		State:     apppb.SessionState_SESSION_STATE_IDLE,
		CreatedMs: time.Now().UnixMilli(),
		Cwd:       m.GetCwd(),
		Agent:     m.GetAgent(),
		UserSent:  proto.Bool(false),
		Parent:    parent,
	}
	var copiedProvider string
	switch {
	case m.GetCopy() != "":
		var err error
		if copiedProvider, err = a.copySession(tx, s, m); err != nil {
			return err
		}
	case m.GetFrom() != "":
		if err := continuePast(tx, s, m); err != nil {
			return err
		}
		// It may be running elsewhere now.
		a.pokeElsewhere()
	case m.GetFork():
		return invalid("fork needs from")
	}
	if m.GetView() {
		if m.GetFrom() == "" || m.GetFork() {
			return invalid("view needs from, in place")
		}
		s.Unlisted = true
	}
	if m.GetForkAt() != "" {
		if s.GetForkFrom() == "" {
			return invalid("fork_at needs a copy")
		}
		if len(m.GetForkAt()) > maxItemID {
			return invalid("fork_at is too long")
		}
		s.ForkAt = m.GetForkAt()
	}
	agent := a.agent(s.GetAgent())
	if agent == nil {
		return &state.Rejection{Code: "unavailable", Message: "no agent " + s.GetAgent() + " on this Node"}
	}
	if err := checkFork(agent, ref(s)); err != nil {
		return err
	}
	terminal, terminalOnly := as[TerminalAgent](agent)
	legacyTerminalView := terminalOnly && m.GetFrom() != "" && !m.GetFork() && !m.GetNativeTerminal()
	if legacyTerminalView {
		s.Unlisted = true
	}
	scratch := s.GetCwd() == ""
	if scratch && a.Scratch == "" {
		return invalid("this Node keeps no sessions outside projects: give a cwd")
	}
	if !scratch {
		// Reading needs only the transcript, so a past session opened to
		// read may have lost its directory, as a removed worktree.
		if err := validDir(s.GetCwd()); err != nil && (!s.GetUnlisted() || !cleanAbs(s.GetCwd())) {
			return err
		} else if err != nil {
			s.Removed = true
		} else {
			s.Cwd = realDir(s.GetCwd())
		}
	}
	if terminalOnly != m.GetNativeTerminal() && !legacyTerminalView {
		return invalid("choose the session type supported by this agent")
	}
	if m.GetNativeTerminal() {
		if a.TerminalHolds == "" || !terminalAvailable(terminal) {
			return invalid("native terminal unavailable")
		}
		if scratch || m.From != "" || m.Copy != "" || m.Permission != "" || m.Model != "" || m.Provider != "" || m.Effort != "" {
			return invalid("a native terminal needs a project directory and uses the CLI's settings")
		}
		if prompt != "" && terminal.TerminalPromptFlag() == "" {
			return invalid("terminal agent cannot accept an initial prompt")
		}
		s.NativeTerminal = true
	}
	if err := chooseExitPrivacy(s, m.ExitPrivacy); err != nil {
		return err
	}
	if parent != "" {
		if err := a.inheritExitPrivacy(tx, s, parent, m.ExitPrivacy != nil); err != nil {
			return err
		}
	}
	memory := m.ClaudeAutoMemory
	if memory == nil && s.GetClaudeAutoMemory() != "" {
		memory = &s.ClaudeAutoMemory
	}
	if err := a.chooseClaudeMemory(s, memory); err != nil {
		return err
	}
	if _, ok := as[Forking](agent); !ok && s.GetForkFrom() != "" {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " cannot copy a conversation"}
	}
	provider := m.GetProvider()
	if a.supportsAgentAccounts(s.GetAgent()) {
		switch {
		case m.GetCopy() != "":
			if provider != "" && provider != copiedProvider {
				return invalid("copying a session must keep its original account")
			}
			provider = copiedProvider
		case m.GetFrom() != "":
			if provider != "" {
				return invalid("continuing a past session must keep its original account")
			}
		case parent != "" && provider == "" && !explicitOwn:
			if p, here, err := a.sessionOn(parent); err == nil && here {
				if parentSess, err := loadSession(tx, p.Session.String()); err == nil && parentSess.GetAgent() == s.GetAgent() && parentSess.GetProvider() != "" {
					provider = parentSess.GetProvider()
				}
			}
		}
	}
	if !s.GetUnlisted() {
		if err := mayRunOwn(tx, s.GetAgent(), provider); err != nil {
			return err
		}
	}
	if !terminalOnly {
		if err := choosePermission(s, agent, m.GetPermission()); err != nil {
			return err
		}
		if err := a.chooseModel(tx, s, provider, m.GetModel(), m.GetEffort()); err != nil {
			return err
		}
	}
	if _, ok, err := tx.Get(sessions, s.GetId()); err != nil || ok {
		if ok {
			return &state.Rejection{Code: "exists", Message: "session already exists"}
		}
		return err
	}
	// Refuse before allocating a directory for a session with a first turn.
	if m.GetPrompt() != "" {
		if err := a.activeSlot(tx, s.Id, false); err != nil {
			return err
		}
	}
	if s.GetNative() != "" {
		if err := a.bindNative(tx, s); err != nil {
			return err
		}
	}
	if scratch {
		if err := a.scratchDir(tx, s); err != nil {
			return err
		}
	}
	inScratch, err := a.isScratch(tx, s.GetCwd())
	if err != nil {
		return err
	}
	if s.GetNativeTerminal() && inScratch {
		return invalid("a native terminal needs a project directory")
	}
	s.Scratch = inScratch
	sp := lookAt(s.GetCwd())
	s.Checkout, s.Home, err = a.placeIn(tx, sp)
	if err != nil {
		return err
	}
	if s.Checkout != "" {
		s.Branch = sp.branch
	}
	if s.NativeTerminal && s.Title == "" {
		s.Title = terminalFallbackTitle(s)
	}
	if prompt != "" {
		if err := tx.Put(terminalPrompts, s.Id, []byte(prompt)); err != nil {
			return err
		}
		s.UserSent = proto.Bool(true)
	}
	if parent != "" {
		if err := a.writeParent(tx, s.Id, parent); err != nil {
			return err
		}
	}
	if err := saveSession(tx, s); err != nil {
		return err
	}
	return a.sessionCreated(tx, s)
}

// continuePast points s at the history entry m names, in place or as a
// fork.
func continuePast(tx state.Tx, s *apppb.Session, m *apppb.CreateSession) error {
	b, ok, err := tx.Get(history, m.GetFrom())
	if err != nil {
		return err
	}
	if !ok {
		return &state.Rejection{Code: "not_found", Message: "no past session " + m.GetFrom()}
	}
	p := &apppb.PastSession{}
	if err := proto.Unmarshal(b, p); err != nil {
		return err
	}
	if s.GetAgent() != "" && s.GetAgent() != p.GetAgent() || s.GetCwd() != "" && s.GetCwd() != p.GetCwd() {
		return invalid("agent and cwd must match the past session")
	}
	s.Agent, s.Cwd = p.GetAgent(), p.GetCwd()
	if s.GetTitle() == "" {
		s.Title = p.GetTitle()
	}
	if m.GetFork() {
		s.ForkFrom = p.GetNative()
		return nil
	}
	s.Native = p.GetNative()
	return nil
}

// copySession points s at a copy of the session m names, on this Node,
// made by its first turn, and returns the original session's provider id.
func (a *App) copySession(tx state.Tx, s *apppb.Session, m *apppb.CreateSession) (string, error) {
	if m.GetFrom() != "" || m.GetAgent() != "" || m.GetCwd() != "" {
		return "", invalid("copy takes its agent and cwd from the session")
	}
	o, err := loadSession(tx, m.GetCopy())
	if err != nil {
		return "", err
	}
	if a.isSwitching(o.GetId()) {
		return "", &state.Rejection{Code: "busy", Message: "session is switching accounts; retry in a moment"}
	}
	if o.GetNative() == "" {
		return "", &state.Rejection{Code: "invalid", Message: "the session has no transcript to copy yet"}
	}
	s.Agent, s.Cwd, s.ForkFrom = o.GetAgent(), o.GetCwd(), o.GetNative()
	s.ExitPrivacy = o.ExitPrivacy
	s.ClaudeAutoMemory = o.GetClaudeAutoMemory()
	// The copied transcript carries the original's titles, which a person's
	// name for it outranks, even when the copy is given a new title.
	s.Named = o.GetNamed()
	if s.GetTitle() == "" {
		s.Title = o.GetTitle()
	}
	return o.GetProvider(), nil
}

// bindNative records that s continues its agent's session s.Native, which
// no other session may continue (including one reserved in memory by an
// unconfirmed provider handoff).
func (a *App) bindNative(tx state.Tx, s *apppb.Session) error {
	id := pastID(s.GetAgent(), s.GetNative())
	if owner := a.handoffOwner(s.GetAgent(), s.GetNative()); owner != "" && owner != s.GetId() {
		return &state.Rejection{Code: "bound", Message: "session " + owner + " already continues it"}
	}
	cur, ok, err := tx.Get(natives, id)
	if err != nil {
		return err
	}
	if ok && string(cur) != s.GetId() {
		return &state.Rejection{Code: "bound", Message: "session " + string(cur) + " already continues it"}
	}
	if err := tx.Put(natives, id, []byte(s.GetId())); err != nil {
		return err
	}
	b, ok, err := tx.Get(history, id)
	if err != nil || !ok {
		return err
	}
	p := &apppb.PastSession{}
	if err := proto.Unmarshal(b, p); err != nil {
		return err
	}
	p.Session = s.GetId()
	if b, err = proto.Marshal(p); err != nil {
		return err
	}
	return tx.Put(history, id, b)
}

// unbindNative releases the agent's session that s continues.
func unbindNative(tx state.Tx, s *apppb.Session) error {
	if s.GetNative() == "" {
		return nil
	}
	id := pastID(s.GetAgent(), s.GetNative())
	cur, ok, err := tx.Get(natives, id)
	if err != nil || !ok || string(cur) != s.GetId() {
		return err
	}
	if err := tx.Delete(natives, id); err != nil {
		return err
	}
	b, ok, err := tx.Get(history, id)
	if err != nil || !ok {
		return err
	}
	p := &apppb.PastSession{}
	if err := proto.Unmarshal(b, p); err != nil {
		return err
	}
	p.Session = ""
	if b, err = proto.Marshal(p); err != nil {
		return err
	}
	return tx.Put(history, id, b)
}

// sendOwn sends for this Network's own devices, and its tokens' callers,
// via naming the token it came with; taking "/compact" alone
// as "session.compact" for an agent that compacts through the Node, so it
// queues as one. A guest's text stays a message: compacting is theirs only
// with guest "session.compact".
func (a *App) sendOwn(tx state.Tx, peer keywire.Peer, via *apppb.TokenSender, m *apppb.SendMessage) error {
	a.mu.Lock()
	paused := a.turnPause != nil
	a.mu.Unlock()
	if paused {
		return &state.Rejection{Code: "busy", Message: "Node is restarting for an update; retry after reconnecting"}
	}
	if m.GetSentId() != "" && !validID(m.GetSentId()) {
		return invalid("sent_id must be 26 lowercase base32 characters")
	}
	if isCompact(m.GetText()) && len(m.GetAttachments()) == 0 && !m.GetSteer() {
		s, err := loadSession(tx, m.GetSessionId())
		if err != nil {
			return err
		}
		if _, ok := as[Compactor](a.agent(s.GetAgent())); ok && s.GetElsewhere() == nil {
			if m.SentId != "" {
				q, err := loadQueue(tx, s.GetId())
				if err != nil || q.hasReceipt(peer.Key.String(), m.SentId) {
					return err
				}
			}
			_, err := a.compactAs(tx, &apppb.CompactSession{SessionId: m.GetSessionId()}, &apppb.QueuedMessage{SentId: m.GetSentId(), Sender: peer.Key.String(), ViaToken: via})
			return err
		}
	}
	return a.sendAs(tx, m, nil, peer.Key.String(), via)
}

// sendAs sends for guest, nil for this Network's own, with the token it
// came with, if any.
func (a *App) sendAs(tx state.Tx, m *apppb.SendMessage, guest *apppb.Guest, sender string, via *apppb.TokenSender) error {
	if len(m.GetText()) > maxPrompt {
		return invalid("text must be at most 65536 bytes")
	}
	if m.GetSentId() != "" && !validID(m.GetSentId()) {
		return invalid("sent_id must be 26 lowercase base32 characters")
	}
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if a.isSwitching(s.GetId()) {
		return &state.Rejection{Code: "busy", Message: "session is switching accounts; retry in a moment"}
	}
	if guest != nil || via != nil {
		if err := refuseArchived(s); err != nil {
			return err
		}
	}
	queue, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	if queue.hasReceipt(sender, m.SentId) {
		return nil
	}
	if len(m.GetAttachments()) > 0 && a.Uploads == "" {
		return invalid("this Node takes no files")
	}
	attachments, err := a.up().attach(m.GetText(), m.GetAttachments())
	if err != nil {
		return err
	}
	if m.GetText() == "" && len(attachments) == 0 {
		return invalid("a message needs text or files")
	}
	wrote := wroteIn(s)
	// The person's next message, from a device of the Network or its
	// command line, withdraws what the agent offered before it; a guest's
	// or a token's does not.
	withdrew := false
	if guest == nil && via == nil {
		if withdrew, err = a.withdrawPrompts(tx, s, apppb.PromptWithdrawal_PROMPT_WITHDRAWAL_SUPERSEDED); err != nil {
			return err
		}
	}
	dirty := s.GetUnlisted() || wrote || withdrew
	if err := a.writeIn(tx, s, guest == nil && via == nil); err != nil {
		return err
	}
	if a.agent(s.GetAgent()) == nil {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
	}
	// Two processes running one session would write over each other.
	if s.GetElsewhere() != nil {
		return &state.Rejection{Code: "elsewhere", Message: "the session runs outside this Node; take it over first"}
	}
	if s.GetProvider() != "" && a.providerSigningIn(s.GetProvider()) {
		return &state.Rejection{Code: "busy", Message: "account is signing in; retry after sign-in finishes"}
	}
	queued := &apppb.QueuedMessage{Text: m.GetText(), Attachments: attachments, Guest: guest, SentId: m.GetSentId(), Sender: sender, ViaToken: via}
	if via == nil {
		queued.Translation, err = queue.newDraft(s, queued.Text)
		if err != nil {
			return err
		}
	}
	if m.GetSteer() && a.steerable(s, queued) {
		q, err := loadQueue(tx, s.GetId())
		if err != nil {
			return err
		}
		blocked, err := q.compactFirst(s)
		if err != nil {
			return err
		}
		if !blocked {
			if err := a.steer(q, s, queued); err != nil {
				return err
			}
			if err := userMessage(tx, s, true); err != nil {
				return err
			}
			return saveIf(tx, s, dirty)
		}
	}
	changed, err := a.submit(tx, s, queued, m.GetSteer())
	if err != nil {
		return err
	}
	// An agent waiting for other sessions hears its user at once.
	if err := userMessage(tx, s, false); err != nil {
		return err
	}
	return saveIf(tx, s, dirty || changed)
}

func (a *App) cancel(tx state.Tx, m *apppb.CancelTurn) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if a.isSwitching(s.GetId()) {
		return &state.Rejection{Code: "busy", Message: "session is switching accounts; retry in a moment"}
	}
	if s.GetRetry() != nil {
		if err := a.dropRetry(tx, s); err != nil {
			return err
		}
		s.LastTurn = outcome(apppb.TurnStatus_TURN_STATUS_CANCELLED, "")
		if err := a.finishQueue(tx, s, true, false); err != nil {
			return err
		}
		return saveSession(tx, s)
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING {
		return &state.Rejection{Code: "not_running", Message: "no turn to cancel"}
	}
	if err := a.endTurn(tx, s, true); err != nil {
		return err
	}
	return saveSession(tx, s)
}

// endTurn ends s's running turn: one not yet handed to the agent at once,
// one it runs as the agent stops. The caller saves s.
func (a *App) endTurn(tx state.Tx, s *apppb.Session, userCancel bool) error {
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	starting := q.starting()
	slog.Info("canceling turn", "agent", s.GetAgent(), "session", s.GetId(), "starting", starting != nil, "user_cancel", userCancel)
	switch {
	case starting != nil:
		// Not yet handed to the agent, so it ends here.
		if q.index.WaitingForMemory {
			// The step observes the committed cancellation before retiring its waiter.
			a.touch(s.Id)
		}
		stopped(s)
		if starting.Translation == nil {
			if err := a.settleCarried(tx, s.GetId(), starting.GetMessages(), apppb.TurnStatus_TURN_STATUS_CANCELLED, "", ""); err != nil {
				return err
			}
			q.sent(starting.GetSender(), starting.GetSentId(), apppb.SentMessage_STATE_REMOVED, "")
			if err := q.clearStarting(""); err != nil {
				return err
			}
		}
		if err := a.returnUnsent(tx, s.Id, true); err != nil {
			return err
		}
		s.LastTurn = outcome(apppb.TurnStatus_TURN_STATUS_CANCELLED, "")
		if userCancel {
			return a.finishQueue(tx, s, true, !starting.GetKeepQueuePaused())
		}
	default:
		s.State = apppb.SessionState_SESSION_STATE_CANCELLING
		a.touch(s.GetId())
	}
	return nil
}

func (a *App) answer(tx state.Tx, m *apppb.AnswerRequest) error {
	if len(m.GetMessage()) > maxMessage {
		return invalid("message must be at most 4096 bytes")
	}
	r, ok, err := loadRequest(tx, m.GetRequestId())
	if err != nil {
		return err
	}
	if !ok {
		return &state.Rejection{Code: "not_found", Message: "no pending request " + m.GetRequestId()}
	}
	if r.GetAnswer() != nil {
		return &state.Rejection{Code: "answered", Message: "the request was already answered"}
	}
	if err := validAnswer(r, m); err != nil {
		return err
	}
	r.Answer = &apppb.Answer{OptionId: m.GetOptionId(), Message: m.GetMessage(), Answers: m.GetAnswers(), Start: m.GetStart(), Remember: m.GetRemember()}
	b, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	if err := tx.Put(requests, r.GetId(), b); err != nil {
		return err
	}
	s, err := loadSession(tx, r.GetSessionId())
	if err != nil && !isNotFound(err) {
		return err
	}
	return requestClosed(tx, s, r, apppb.RequestOutcome_REQUEST_OUTCOME_ANSWERED)
}

func validDir(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return invalid("cwd must be an absolute, clean path")
	}
	if !dirExists(dir) {
		return invalid("cwd must be an existing directory")
	}
	return nil
}

// realDir is dir with its links resolved, as agents record where they ran
// (/private/tmp for /tmp on macOS), so a directory has one name; dir if it
// cannot be resolved.
func realDir(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

func dirExists(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

func validID(id string) bool { return uri.ValidID(id) }
