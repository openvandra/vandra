package app

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	accountSwitchTimeout       = 25 * time.Second
	accountSwitchFinishTimeout = 5 * time.Second
)

var errNeedDefaultProbe = errors.New("default account state unknown")

func (a *App) isSwitching(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.switching[id]
}

func (a *App) markAccountSwitched(id string) {
	a.mu.Lock()
	a.switchedAccount[id] = true
	a.mu.Unlock()
}

func (a *App) clearAccountSwitched(id string) {
	a.mu.Lock()
	delete(a.switchedAccount, id)
	a.mu.Unlock()
}

func (a *App) isAccountSwitched(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.switchedAccount[id]
}

func (a *App) agentSigningIn(id string) bool {
	if a.mgr == nil {
		return false
	}
	a.mgr.mu.Lock()
	defer a.mgr.mu.Unlock()
	return a.mgr.signing[id]
}

// updateCommandUnlocked serves command "session.update". Ordinary updates run
// in a single store transaction; switching a started local-account session
// runs a reserve -> plugin transfer -> recheck/commit -> finalize sequence.
func (a *App) updateCommandUnlocked(ctx context.Context, command state.UnlockedCall) error {
	runCtx := withActor(WithoutTx(ctx), deviceActor(command.Peer))
	if command.Peer.Role == keywire.RoleGuest {
		return a.update(runCtx, func(tx state.Tx) error {
			return a.guestCommand(command.Name)(runCtx, state.Call{
				Tx:      tx,
				Peer:    command.Peer,
				Name:    command.Name,
				Payload: command.Payload,
			})
		})
	}
	var m apppb.UpdateSession
	if proto.Unmarshal(command.Payload, &m) != nil {
		return invalid("malformed payload")
	}
	t, _ := tokenFrom(ctx, command.Peer)
	var reaches func(*apppb.Session) bool
	if t != nil {
		reaches = func(s *apppb.Session) bool { return a.scopeReaches(t.GetScope(), s) }
	}

	type switchPlan struct {
		agent         string
		native        string
		from          string
		to            string
		turns         int64
		targetVersion string
		held          *lease
		asw           AccountSwitcher
	}
	var plan *switchPlan

	release := func() {
		if plan == nil {
			return
		}
		p := plan
		plan = nil
		a.endAccountSwitch(m.GetSessionId(), p.from, p.to)
		if p.held != nil {
			p.held.release()
		}
		a.touch(m.GetSessionId())
	}
	defer release()

	// Phase 1: either complete an ordinary update in one transaction, or
	// validate and reserve a started-session local-account switch. If the
	// default login state is unknown/failed, probe it once outside BoltDB first.
	var probeAgent string
	runPhase1 := func(allowProbe bool) error {
		return a.update(runCtx, func(tx state.Tx) error {
			s, err := loadSession(tx, m.GetSessionId())
			if err != nil {
				return err
			}
			if a.isSwitching(s.GetId()) {
				return &state.Rejection{Code: "busy", Message: "session is already switching accounts; retry in a moment"}
			}
			needSwitch := m.Provider != nil && *m.Provider != s.GetProvider() &&
				a.supportsAgentAccounts(s.GetAgent()) && (s.GetNative() != "" || s.GetTurns() > 0)
			if !needSwitch {
				if m.Provider != nil && *m.Provider != s.GetProvider() {
					if err := a.checkTerminalSwitchConflict(s.GetId(), s.GetProvider(), *m.Provider); err != nil {
						return err
					}
				}
				return a.updateSessionCmd(tx, command.Peer, &m, reaches)
			}
			if t != nil || !device(command.Peer) || !a.pairedForGood(command.Peer) {
				return &state.Rejection{Code: "forbidden", Message: "only permanent Network devices may switch local agent accounts"}
			}
			if !a.supportsAgentAccountSwitch(s.GetAgent()) {
				return invalid("cannot change account after a conversation has started")
			}
			if err := a.checkSessionSwitchIdle(tx, s, false); err != nil {
				return err
			}
			targetID := *m.Provider
			targetVersion, err := a.validateSwitchTarget(tx, s.GetAgent(), targetID, allowProbe)
			if err != nil {
				if errors.Is(err, errNeedDefaultProbe) {
					probeAgent = s.GetAgent()
				}
				return err
			}
			// Dry-run all other requested fields before transferring files.
			if err := a.validateSwitchUpdateFields(tx, command.Peer, s, &m, reaches); err != nil {
				return err
			}
			// A session with turns > 0 but no bound native id has no native files
			// to transfer; apply the switch directly in this transaction.
			if s.GetNative() == "" {
				if err := a.checkTerminalSwitchConflict(s.GetId(), s.GetProvider(), targetID); err != nil {
					return err
				}
				if err := a.applySwitchedSessionUpdate(tx, command.Peer, s, &m, reaches); err != nil {
					return err
				}
				a.markAccountSwitched(s.GetId())
				return nil
			}
			held, gated := a.gens.tryAcquire(s.GetAgent())
			if gated {
				return &state.Rejection{Code: "busy", Message: "agent " + s.GetAgent() + " is busy; retry in a moment"}
			}
			if held == nil {
				return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
			}
			asw, ok := as[AccountSwitcher](held.Agent)
			if !ok || !asw.AgentAccounts() || !asw.AccountSwitchSupported() {
				held.release()
				return invalid("cannot change account after a conversation has started")
			}
			if err := a.beginAccountSwitch(s.GetId(), s.GetProvider(), targetID); err != nil {
				held.release()
				return err
			}
			plan = &switchPlan{
				agent:         s.GetAgent(),
				native:        s.GetNative(),
				from:          s.GetProvider(),
				to:            targetID,
				turns:         s.GetTurns(),
				targetVersion: targetVersion,
				held:          held,
				asw:           asw,
			}
			return nil
		})
	}
	err := runPhase1(true)
	if errors.Is(err, errNeedDefaultProbe) && probeAgent != "" {
		a.probeDefaultAccountForSwitch(ctx, probeAgent)
		err = runPhase1(false)
	}
	if err != nil || plan == nil {
		return err
	}

	// Phase 2: transfer per-session files in the plugin outside BoltDB tx.
	tctx, tcancel := context.WithTimeout(ctx, accountSwitchTimeout)
	transferErr := plan.asw.AccountTransfer(tctx, plan.native, plan.from, plan.to)
	tcancel()
	if transferErr != nil {
		return switchTransferRejection(transferErr)
	}

	// Phase 3: re-verify idle state and target account, then commit.
	commitErr := a.update(runCtx, func(tx state.Tx) error {
		s, err := loadSession(tx, m.GetSessionId())
		if err != nil {
			return err
		}
		if s.GetNative() != plan.native || s.GetProvider() != plan.from || s.GetTurns() != plan.turns {
			return &state.Rejection{Code: "busy", Message: "session changed while switching accounts; retry"}
		}
		if err := a.checkSessionSwitchIdle(tx, s, true); err != nil {
			return err
		}
		if _, err := a.validateSwitchTarget(tx, s.GetAgent(), plan.to, false); err != nil {
			return err
		}
		return a.applySwitchedSessionUpdate(tx, command.Peer, s, &m, reaches)
	})
	committed := commitErr == nil
	if committed {
		a.markAccountSwitched(m.GetSessionId())
	}

	// Phase 4: finalize (or abort) pending ownership in the plugin.
	fctx, fcancel := context.WithTimeout(context.WithoutCancel(ctx), accountSwitchFinishTimeout)
	_ = plan.asw.AccountTransferFinish(fctx, plan.native, plan.from, plan.to, committed)
	fcancel()

	agentID, toID, targetVersion := plan.agent, plan.to, plan.targetVersion
	release()
	if committed && toID != "" && targetVersion != "" {
		a.triggerAccountPlanRead(agentID, toID, targetVersion)
	}
	return commitErr
}

func (a *App) checkTerminalSwitchConflict(sessionID, fromID, toID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.checkTerminalSwitchConflictLocked(sessionID, fromID, toID)
}

func (a *App) checkTerminalSwitchConflictLocked(sessionID, fromID, toID string) error {
	if a.pluginTerminals.has(sessionID) {
		return &state.Rejection{Code: "busy", Message: "session has an open live terminal; close it before switching accounts"}
	}
	for _, id := range []string{fromID, toID} {
		if id == "" {
			continue
		}
		if st := a.accountOps[id]; st != nil && st.terminals > 0 {
			return &state.Rejection{Code: "busy", Message: "account has an open live terminal; close it before switching accounts"}
		}
	}
	return nil
}

func (a *App) beginAccountSwitch(sessionID, fromID, toID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.switching[sessionID] {
		return &state.Rejection{Code: "busy", Message: "session is already switching accounts; retry in a moment"}
	}
	if a.active[sessionID] != nil {
		return &state.Rejection{Code: "busy", Message: "wait for the current turn to finish before changing accounts"}
	}
	if a.archiving[sessionID] {
		return &state.Rejection{Code: "busy", Message: "session is being archived"}
	}
	if _, stopping := a.stopping[sessionID]; stopping {
		return &state.Rejection{Code: "busy", Message: "session process is being stopped or started"}
	}
	if _, asked := a.stopAsks[sessionID]; asked {
		return &state.Rejection{Code: "busy", Message: "session process is being stopped or started"}
	}
	if err := a.checkTerminalSwitchConflictLocked(sessionID, fromID, toID); err != nil {
		return err
	}
	for _, id := range []string{fromID, toID} {
		if id == "" {
			continue
		}
		if st := a.accountOps[id]; st != nil {
			if st.signing {
				return &state.Rejection{Code: "busy", Message: "account is signing in; wait for sign-in to finish"}
			}
			if st.deleting {
				return &state.Rejection{Code: "busy", Message: "account is being removed"}
			}
		}
	}
	a.switching[sessionID] = true
	if fromID != "" {
		a.accountOpLocked(fromID).switching++
	}
	if toID != "" && toID != fromID {
		a.accountOpLocked(toID).switching++
	}
	return nil
}

func (a *App) endAccountSwitch(sessionID, fromID, toID string) {
	a.mu.Lock()
	delete(a.switching, sessionID)
	var waiters []string
	releaseAcct := func(id string) {
		if id == "" {
			return
		}
		if st := a.accountOps[id]; st != nil && st.switching > 0 {
			st.switching--
			waiters = append(waiters, a.takeAccountOpWaitersLocked(id)...)
			a.pruneAccountOpLocked(id)
		}
	}
	releaseAcct(fromID)
	if toID != fromID {
		releaseAcct(toID)
	}
	a.mu.Unlock()
	a.wakeAccountOpWaiters(waiters)
}

// checkSessionSwitchIdle enforces that s has no active turn, queued delivery,
// pending approval, retry, background task, archive, or external process.
func (a *App) checkSessionSwitchIdle(tx state.Tx, s *apppb.Session, selfSwitching bool) error {
	if s.GetUnlisted() {
		return refuseArchived(s)
	}
	if s.GetElsewhere() != nil {
		return &state.Rejection{Code: "elsewhere", Message: "the session runs outside this Node; take it over first"}
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		return &state.Rejection{Code: "busy", Message: "wait for the current turn to finish before changing accounts"}
	}
	if s.GetRetry() != nil {
		return &state.Rejection{Code: "busy", Message: "cancel the pending retry before changing accounts"}
	}
	if len(s.GetBackground()) > 0 || anyRunning(subagentsNow(s.GetSubagents(), s.GetBackground(), s)) {
		return &state.Rejection{Code: "busy", Message: "wait for background tasks to finish before changing accounts"}
	}
	db, err := readPools(tx)
	if err != nil {
		return err
	}
	if _, bound := db.Sessions[s.GetId()]; bound {
		return invalid("unbind the provider pool before changing provider or model")
	}
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	if q.starting() != nil || q.index.GetWaitingForSlot() || q.index.GetWaitingForMemory() || (len(q.index.GetOrder()) > 0 && !q.index.GetPaused()) {
		return &state.Rejection{Code: "busy", Message: "messages are waiting to run; let them finish or pause the queue before changing accounts"}
	}
	pending, err := a.hasPendingRequest(tx, s.GetId())
	if err != nil {
		return err
	}
	if pending {
		return &state.Rejection{Code: "busy", Message: "answer pending requests before changing accounts"}
	}
	a.mu.Lock()
	active := a.active[s.GetId()] != nil
	archiving := a.archiving[s.GetId()]
	switching := !selfSwitching && a.switching[s.GetId()]
	_, stopping := a.stopping[s.GetId()]
	_, asked := a.stopAsks[s.GetId()]
	a.mu.Unlock()
	if active {
		return &state.Rejection{Code: "busy", Message: "wait for the current turn to finish before changing accounts"}
	}
	if archiving {
		return &state.Rejection{Code: "busy", Message: "session is being archived"}
	}
	if switching {
		return &state.Rejection{Code: "busy", Message: "session is already switching accounts; retry in a moment"}
	}
	if stopping || asked {
		return &state.Rejection{Code: "busy", Message: "session process is being stopped or started"}
	}
	return nil
}

func (a *App) hasPendingRequest(tx state.Tx, sessionID string) (bool, error) {
	_, ids := a.waitingRequests(sessionID)
	a.mu.Lock()
	for rid := range a.pendingAsks[sessionID] {
		ids = append(ids, rid)
	}
	a.mu.Unlock()
	for _, rid := range ids {
		b, ok, err := tx.Get(requests, rid)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		var r apppb.Request
		if proto.Unmarshal(b, &r) == nil && r.GetAnswer() == nil {
			return true, nil
		}
	}
	return false, nil
}

func (a *App) probeDefaultAccountForSwitch(ctx context.Context, agentID string) {
	gen := a.gens.currentOf(agentID)
	if gen == nil {
		return
	}
	a.probeAccount(ctx, gen)
}

func (a *App) validateSwitchTarget(tx state.Tx, agentID, targetID string, allowProbe bool) (string, error) {
	agent := a.agent(agentID)
	if agent == nil {
		return "", &state.Rejection{Code: "unavailable", Message: "agent " + agentID + " is not available on this Node"}
	}
	if targetID == "" {
		if err := mayRunOwn(tx, agentID, ""); err != nil {
			return "", err
		}
		if a.agentSigningIn(agentID) {
			return "", &state.Rejection{Code: "busy", Message: "the default sign-in is signing in; wait for sign-in to finish"}
		}
		b, ok, err := tx.Get(agents, agentID)
		if err != nil {
			return "", err
		}
		var ag apppb.Agent
		st := apppb.AgentState_AGENT_STATE_UNSPECIFIED
		if ok && proto.Unmarshal(b, &ag) == nil {
			st = ag.GetState()
		}
		switch st {
		case apppb.AgentState_AGENT_STATE_READY:
			if r := ag.GetRestrictions(); r.GetRestricted() && !slices.Contains(r.GetAllowed(), apppb.AgentUse_AGENT_USE_PERSON) {
				return "", &state.Rejection{Code: "unavailable", Message: cmp.Or(r.GetReason(), "the default sign-in cannot be used for sessions")}
			}
			return "", nil
		case apppb.AgentState_AGENT_STATE_SIGNED_OUT:
			return "", &state.Rejection{Code: "unavailable", Message: "the default sign-in is signed out; sign in first"}
		default:
			if allowProbe {
				return "", errNeedDefaultProbe
			}
			if st == apppb.AgentState_AGENT_STATE_FAILED && ag.GetProblem() != "" {
				return "", &state.Rejection{Code: "unavailable", Message: "could not verify the default sign-in: " + ag.GetProblem()}
			}
			return "", &state.Rejection{Code: "unavailable", Message: "could not verify the default sign-in status; sign in and try again"}
		}
	}
	p, err := loadProvider(tx, targetID)
	if isNotFound(err) {
		return "", invalid("account not found on this Node")
	}
	if err != nil {
		return "", err
	}
	if !isLocalAgentAccount(p.GetKind()) || p.GetAgent() != agentID {
		return "", invalid("account " + p.GetName() + " does not belong to agent " + agentID + " on this machine")
	}
	a.mu.Lock()
	st := a.accountOps[targetID]
	signing := st != nil && st.signing
	deleting := st != nil && st.deleting
	a.mu.Unlock()
	if signing {
		return "", &state.Rejection{Code: "busy", Message: "account " + p.GetName() + " is signing in; wait for sign-in to finish"}
	}
	if deleting {
		return "", &state.Rejection{Code: "busy", Message: "account " + p.GetName() + " is being removed"}
	}
	if p.GetState() != apppb.AgentState_AGENT_STATE_READY {
		return "", &state.Rejection{Code: "unavailable", Message: "account " + p.GetName() + " is not signed in; sign in first"}
	}
	return p.GetKeyVersion(), nil
}

func (a *App) validateSwitchUpdateFields(tx state.Tx, peer keywire.Peer, s *apppb.Session, m *apppb.UpdateSession, reaches func(*apppb.Session) bool) error {
	agent := a.agent(s.GetAgent())
	if agent == nil {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
	}
	if _, terminal := as[TerminalAgent](agent); terminal || s.GetNativeTerminal() {
		return invalid("choose the model in the native terminal")
	}
	clone := proto.Clone(s).(*apppb.Session)
	if m.ExitPrivacy != nil {
		if !device(peer) {
			return forbidden()
		}
		if err := chooseExitPrivacy(clone, m.ExitPrivacy); err != nil {
			return err
		}
	}
	if m.CompactThreshold != nil && m.GetCompactThreshold() != -1 {
		if err := validateThreshold(m.GetCompactThreshold()); err != nil {
			return err
		}
		if _, ok := as[IdleCompactor](agent); !ok || clone.GetNativeTerminal() {
			return invalid("this session does not support idle compaction")
		}
	}
	if m.CompactPriority != nil {
		switch m.GetCompactPriority() {
		case "inherit", "on", "off":
		default:
			return invalid("compactPriority must be inherit, on or off")
		}
	}
	if err := a.chooseClaudeMemory(clone, m.ClaudeAutoMemory); err != nil {
		return err
	}
	if m.Title != nil {
		if err := validTitle(m.GetTitle()); err != nil {
			return err
		}
	}
	if err := a.updateModelAllowAccountSwitch(tx, clone, m.Provider, m.Model, m.Effort); err != nil {
		return err
	}
	if m.Permission != nil {
		if m.GetPermissionRevision() != clone.GetPermissionRevision() {
			return &state.Rejection{Code: "stale", Message: "the permission changed since"}
		}
		if m.GetPermission() == "" {
			return invalid("level must be set")
		}
		if err := choosePermission(clone, agent, m.GetPermission()); err != nil {
			return err
		}
	}
	if m.Router != nil {
		if !device(peer) {
			return &state.Rejection{Code: "forbidden", Message: "only Network devices choose routers"}
		}
		if err := cleanRouter(m.GetRouter()); err != nil {
			return err
		}
		if !a.routerKnown(context.Background(), m.GetRouter()) {
			return invalid("router unavailable on this Node")
		}
	}
	if m.Parent != nil {
		// Validate parent accessibility without mutating edges yet.
		if *m.Parent != "" {
			p, here, err := a.sessionOn(*m.Parent)
			if err != nil {
				return err
			}
			if !here {
				return &state.Rejection{Code: "unsupported", Message: "parent must be a session on this Node"}
			}
			owner, err := loadSession(tx, p.Session.String())
			if err != nil {
				return err
			}
			if reaches != nil && !reaches(owner) {
				return &state.Rejection{Code: "forbidden", Message: "changing parent requires control of the parent and the subtree"}
			}
		}
	}
	return nil
}

func (a *App) applySwitchedSessionUpdate(tx state.Tx, peer keywire.Peer, s *apppb.Session, m *apppb.UpdateSession, reaches func(*apppb.Session) bool) error {
	return a.updateSessionCmdWith(tx, peer, s, m, reaches, true)
}

func switchTransferRejection(err error) error {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "busy") || strings.Contains(low, "in use") || strings.Contains(low, "holds this session") || strings.Contains(low, "held session"):
		return &state.Rejection{Code: "busy", Message: msg}
	case strings.Contains(low, "not signed in"):
		return &state.Rejection{Code: "unavailable", Message: msg}
	default:
		return &state.Rejection{Code: "failed", Message: msg}
	}
}
