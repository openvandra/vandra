package app

import (
	"context"
	"errors"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/idlecompact"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Waker is an Agent whose sessions may begin a turn on their own while the
// Node runs none of theirs, as on news that a background task ended.
type Waker interface {
	// Woken has the agent call woke with a session's id as it begins such
	// a turn; woke does not block.
	Woken(woke func(id string))
	// Awake says whether the agent runs a turn of s that it began on its
	// own and that no one follows.
	Awake(s SessionRef) bool
	// FollowWoken follows that turn, as Turn would have, from where the
	// agent began it, and returns when it ends; ErrNoTurn if there is none.
	FollowWoken(ctx context.Context, s SessionRef, out Output) error
}

// Dormancy is a Waker's guarantee that no independent turn can begin
// until the Node next starts work or a process for this session.
type Dormancy interface {
	Dormant(ctx context.Context, s SessionRef) bool
}

// listenWoken has a Waker agent touch the sessions that begin a turn on
// their own, for step to follow, and a Pruner ask which have background
// tasks running.
func (a *App) listenWoken(agent Agent) {
	if w, ok := as[Waker](agent); ok {
		w.Woken(a.touch)
	}
	if p, ok := as[Pruner](agent); ok {
		p.PruneAround(a.taskState)
	}
	if s, ok := as[Settler](agent); ok {
		s.Settles(a.earlierSettled)
	}
}

func agentAwake(agent Agent, s *apppb.Session) bool {
	w, ok := as[Waker](agent)
	if !ok {
		return false
	}
	awake := ref(s)
	runAt(agent, &awake)
	return w.Awake(awake)
}

// woken starts following the turn s's agent began on its own, if it did:
// a turn with no prompt, recorded as any other.
func (a *App) woken(tx state.Tx, s *apppb.Session, agent Agent, procs **processAsk, startingAccount *string) (*turn, error) {
	if !agentAwake(agent, s) {
		return nil, nil
	}
	if gen := a.gens.currentOf(s.GetAgent()); gen != nil && onOwnAccount(s) && a.gens.unreported(gen) {
		// Followed once the account has said whether it allows it.
		a.waitAccount(gen, s.GetId())
		return nil, nil
	}
	if err := a.mayRun(tx, s, apppb.AgentUse_AGENT_USE_SCHEDULED); err != nil {
		var refused *state.Rejection
		if errors.As(err, &refused) {
			// Not followed: what it does is not recorded as a turn.
			return nil, nil
		}
		return nil, err
	}
	if err := a.admitSession(tx, s); err != nil {
		var refused *state.Rejection
		if errors.As(err, &refused) {
			return nil, nil
		}
		return nil, err
	}
	provider, planless, gone, err := a.processProvider(tx, s, agent, procs)
	if err != nil || gone {
		return nil, err
	}
	if provider != nil && isLocalAgentAccount(provider.Kind) {
		if startingAccount == nil {
			return nil, nil
		}
		if _, ok := a.beginAccountTurnStartWait(provider.ID, s.GetId()); !ok {
			return nil, nil
		}
		*startingAccount = provider.ID
	}
	s.Turns++
	s.State = apppb.SessionState_SESSION_STATE_RUNNING
	s.ActiveMs = time.Now().UnixMilli()
	r := ref(s)
	r.Provider = provider
	a.bridgeEffort(s.GetAgent(), &r)
	r.Turn = turnName(s.GetId(), turnID(s.GetTurns()))
	r.Tools = a.offeredTools(tx, false)
	r.MCPServers = a.sessionMCPServers(tx, s.GetAgent(), s.GetCwd())
	level := runAt(agent, &r)
	rev := s.GetPermissionRevision()
	t := &turn{level: level, agent: agent, ref: r, woken: true, planless: planless, use: apppb.AgentUse_AGENT_USE_SCHEDULED, startRevision: rev, revision: rev,
		record: &apppb.Turn{Id: turnID(s.GetTurns()), Woken: true, StartReason: apppb.StartReason_START_REASON_WOKEN, Provider: proto.String(providerID(provider)), Model: proto.String(s.GetModel()), Effort: proto.String(s.GetEffort())}}
	price, err := priceThrough(tx, provider)
	if err != nil {
		return nil, err
	}
	if _, ok := as[IdleCompactor](agent); ok {
		n, err := threshold(tx, s)
		if err != nil {
			return nil, err
		}
		t.record.CompactThreshold = proto.Int64(idlecompact.Threshold(n, s.CompactWindow))
	}
	price.record(t.record)
	if t.record.Via, err = viaThrough(tx, s, providerID(provider)); err != nil {
		return nil, err
	}
	if err := a.turnStarted(tx, s, t.record); err != nil {
		return nil, err
	}
	if err := saveTurn(tx, s.GetId(), t.record); err != nil {
		return nil, err
	}
	return t, saveSession(tx, s)
}
