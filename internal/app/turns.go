package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/autocompact"
	"github.com/openvandra/vandra/internal/app/internal/turnctx"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// endTimeout bounds each attempt to record a turn's end.
const endTimeout = 5 * time.Second

type turn struct {
	replies       *replyTranslations
	pool          *poolAttempt
	followingPool bool
	// Guarded by App.mu. Finish restoring rejected steering before dispatch.
	steeringDone       chan struct{}
	steeringCancel     context.CancelFunc
	failSteering       context.CancelFunc
	steeringClosed     bool
	steeringPending    bool
	routeVia           atomic.Pointer[apppb.TurnVia]
	routeMu            sync.Mutex
	routed             bool
	upstream           *routedUpstream
	submitted          atomic.Bool
	effortReset        atomic.Bool
	recoveredTransient bool
	// limitReset is when the latest plan limit the turn reached resets,
	// in Unix milliseconds; 0 while it has reached none.
	limitReset  atomic.Int64
	homeVersion string
	agent       Agent
	coldModels  bool // no named choices at dispatch
	// lease holds the generation agent belongs to while the turn runs.
	lease *lease
	ref   SessionRef
	// level is the session's level the turn started at, which ref names
	// as the agent runs it.
	level  string
	prompt Prompt
	// Keep the original entry until dispatch, including sender and file references.
	entry *apppb.QueuedMessage
	// removed says the session's directory must be rebuilt first.
	removed bool
	// reattach follows a turn the last Node started, and woken one the
	// agent began on its own.
	reattach, woken bool
	// planless follows a process whose provider is no longer usable:
	// nothing it says of a plan is recorded.
	planless bool
	managed  bool
	ctx      context.Context
	cancel   context.CancelCauseFunc
	// alive is when the agent last showed a sign of life, in Unix
	// nanoseconds.
	alive atomic.Int64
	stall time.Duration
	// retry is the attempt of a turn the Node resumed, 0 for others.
	retry uint32
	// use is how the turn was asked for, to be allowed by what the
	// agent's account permits; unspecified for one followed again.
	use apppb.AgentUse
	// record is the turn's entry in turns/<session>.
	record *apppb.Turn
	// images holds the bytes of live items' images by blob name, imagesOf
	// their names by item, and imageBytes their size; guarded by App.mu.
	images     map[string][]byte
	imagesOf   map[string][]string
	imageBytes int
	// asks counts pending requests and calls the tool calls under way;
	// guarded by App.mu.
	asks, calls int
	// waiting holds the ids of the requests Ask waits on; guarded by
	// App.mu, at most maxAsks.
	waiting map[string]struct{}
	// startRevision is the permission revision the turn started at;
	// revision the latest one in force or tried, and changing whether a
	// change is under way. The last two are guarded by App.mu.
	startRevision int64
	revision      int64
	changing      bool
	// afterAccountSwitch marks the first turn after switching local accounts
	// so a failure reports honestly without scheduling an automatic retry.
	afterAccountSwitch bool
	// handoff fields remember an in-flight provider handoff on this turn so
	// an explicit pre-start rejection can roll both Native and PriorNatives back.
	handoffMu      sync.Mutex
	handoffAgent   string
	handoffPrev    string
	handoffBound   string
	handoffSession string
	handoffPrior   []*apppb.PriorNative
}

// step brings session id's agent in line with its state: it hands a pending
// turn to the agent, cancels a turn being cancelled, and ends turns no
// agent is running.
func (a *App) step(ctx context.Context, id string) error {
	// The single step loop waits outside the store transaction. A failed
	// installation releases it without losing any pending session.
	for {
		a.mu.Lock()
		pause := a.turnPause
		if pause == nil {
			a.stepping = true
			a.mu.Unlock()
			break
		}
		a.mu.Unlock()
		select {
		case <-pause:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() { a.mu.Lock(); a.stepping = false; a.mu.Unlock() }()
	var waitingForMemory bool
	var deliver func(bool)
	var start, running *turn
	var version string
	var seen *apppb.Session
	// held leases the generation of the session's agent a turn would
	// start on, for the turn to keep.
	var held *lease
	// startingAccount holds the local agent account turn-start reservation
	// from before commit until start is inserted into a.active.
	var startingAccount string
	defer func() {
		if startingAccount != "" {
			a.endAccountTurnStart(startingAccount)
		}
	}()
	idleEnabled := a.activeCompactPolicy(ctx) != nil
	err := a.updateFollowing(ctx, id, func(tx state.Tx, ask **heldAsk, procs **processAsk) error {
		waitingForMemory = false
		start, running, seen = nil, nil, nil
		if startingAccount != "" {
			a.endAccountTurnStart(startingAccount)
			startingAccount = ""
		}
		if held != nil {
			held.release()
			held = nil
		}
		s, err := loadSession(tx, id)
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		a.mu.Lock()
		t := a.active[id]
		a.mu.Unlock()
		running, seen = t, s
		if t == nil && a.stopBusy(id) {
			// Looked at again once its process has stopped or started.
			return nil
		}
		var queue *sessionQueue
		var q *apppb.QueuedMessage
		if t == nil && s.GetState() == apppb.SessionState_SESSION_STATE_RUNNING {
			if queue, err = loadQueue(tx, id); err != nil {
				return err
			}
			q = queue.starting()
			if staleDraft(queue, q) {
				return a.changeTranslation(queue, s, queue.index.Translation)
			}
			if a.awaitText(ctx, queue, q) {
				return nil
			}
			if q != nil {
				if waitingForMemory, err = a.holdForMemory(queue); err != nil || waitingForMemory {
					return err
				}
			}
		}
		var agent Agent
		if t == nil {
			if onOwnAccount(s) {
				b, _, err := tx.Get(sharePrivate, homePlanVersion+s.GetAgent())
				if err != nil {
					return err
				}
				version = string(b)
			} else if p, err := loadProvider(tx, s.GetProvider()); err == nil && isLocalAgentAccount(p.GetKind()) {
				version = p.GetKeyVersion()
			}
			l, gated := a.gens.tryAcquire(s.GetAgent())
			if gated {
				// An operation holds the agent: the session is looked at
				// again once it lets go.
				slog.Info("session waiting for agent gate", "agent", s.GetAgent(), "session", id)
				a.waitGate(s.GetAgent(), id)
				return nil
			}
			if l == nil && a.waitReplacement(s.GetAgent(), id) {
				return nil
			}
			if held = l; l != nil {
				agent = l.Agent
			}
		}
		switch {
		case t != nil:
			if s.GetState() == apppb.SessionState_SESSION_STATE_CANCELLING {
				t.cancel(nil)
				return nil
			}
			deliver, err = a.takeSteering(tx, id, t)
			return err
		case q != nil && held != nil && useOf(q) != apppb.AgentUse_AGENT_USE_PERSON && onOwnAccount(s) && a.gens.unreported(held.generation):
			// A person's own turn is allowed on every account; any other
			// may not be, so it starts once the account has first said
			// what it permits.
			gen := held.generation
			held.release()
			held = nil
			a.waitAccount(gen, id)
			return nil
		case q != nil:
			pool, err := a.startPool(tx, s, useOf(q))
			if err != nil {
				var rejection *state.Rejection
				if !errors.As(err, &rejection) {
					return err
				}
				return a.failStarting(tx, s, q, rejection.Message)
			}
			if pool != nil && onOwnAccount(s) {
				b, _, err := tx.Get(sharePrivate, homePlanVersion+s.GetAgent())
				if err != nil {
					return err
				}
				version = string(b)
			}
			// One whose agent cannot say starts: the turn learns it, and
			// waits within a bound.
			if hold, _, err := a.holdsFor(tx, s, agent, q.GetId(), ask); err != nil || hold {
				if err == nil {
					// Run on the process carrying it, it would wait as the
					// session's turn, and nothing could follow what the
					// process does meanwhile.
					err = a.holdStarting(queue, s, q, agent)
				}
				if held != nil {
					held.release()
					held = nil
				}
				return err
			}
			orig := q
			q = translatedEntry(orig)
			prompt := Prompt{Text: q.GetText()}
			cmd := q.GetCommand().GetCompact()
			compact := cmd != nil
			if compact {
				if err := compactCapability(s, agent, cmd.GetInstructions()); err != nil {
					return a.failStarting(tx, s, q, err.Error())
				}
			}
			sent := q.GetAttachments()
			files, ferr := a.up().files(q.GetText(), sent)
			messages := q.GetMessages()
			guest := q.GetGuest()
			if ferr != nil {
				return a.failStarting(tx, s, orig, ferr.Error())
			}
			prompt.Files = placed(agent, files)
			if agent == nil {
				// Accepted while the agent was here; it has gone since.
				gone := "agent " + s.GetAgent() + " is not available on this Node"
				return a.failStarting(tx, s, orig, gone)
			}
			// Allowed when it was queued, it may not be now: the account
			// the agent is signed in with may have changed since.
			if rej := a.mayRun(tx, s, useOf(q)); rej != nil {
				var refusal *state.Rejection
				if !errors.As(rej, &refusal) {
					return rej
				}
				return a.failStarting(tx, s, orig, refusal.Message)
			}
			if refused, err := a.exitDefault(tx, s); err != nil || refused != "" {
				if err != nil {
					return err
				}
				return a.failStarting(tx, s, orig, refused)
			}
			provider, refused, err := a.turnProvider(tx, s)
			if err != nil {
				return err
			}
			if refused == "" && provider != nil && isLocalAgentAccount(provider.Kind) {
				var ok bool
				refused, ok = a.beginAccountTurnStart(provider.ID)
				if ok {
					startingAccount = provider.ID
				}
			}
			if refused != "" {
				o, err := providerFailure(tx, s)
				if err != nil {
					return err
				}
				if s.GetProvider() == "" {
					o.Error = refused
					o.ProviderName = ""
				}
				return a.failStartingOutcome(tx, s, orig, o)
			}
			if err := queue.handOver(orig, turnID(s.Turns+1), false); err != nil {
				return err
			}
			if err := queue.clearStarting(turnID(s.Turns + 1)); err != nil {
				return err
			}
			rev := s.GetPermissionRevision()
			s.Turns++
			r := ref(s)
			r.Provider = provider
			r.CustomModel = s.GetCustomModel()
			r.ResetEffort = s.GetResetEffort() && !compact
			a.bridgeEffort(s.GetAgent(), &r)
			r.Turn = turnName(s.GetId(), turnID(s.GetTurns()))
			r.Tools = a.offeredTools(guest != nil)
			managed, err := a.guestManaged(tx, guest)
			if err != nil {
				return err
			}
			if guest != nil {
				if !managed {
					r.Permission, err = guestPermission(agent, s.GetPermission())
					if err != nil {
						return err
					}
				}
				r.Tools = nil
			}
			level := runAt(agent, &r)
			start = &turn{entry: orig, level: level, managed: managed, agent: agent, ref: r, prompt: prompt, removed: s.GetRemoved(), startRevision: rev, revision: rev, retry: q.GetRetry(), use: useOf(q), afterAccountSwitch: a.isAccountSwitched(id),
				// Unrecorded from the start, so clients show its prompt as it
				// leaves the queue, not only once the turn has begun.
				record: &apppb.Turn{Id: turnID(s.GetTurns()), StartReason: q.GetStartReason(), DecisionId: q.GetDecisionId(), Priority: q.GetPriority(), TriggerSource: q.GetTriggerSource(), Compaction: compact, CompactInstructions: cmd.GetInstructions(), Prompt: prompt.Text, Attachments: a.shown(s.GetId(), turnID(s.GetTurns()), sent), Messages: messages, Guest: guest, SentId: q.GetSentId(), Sender: q.GetSender(), ViaToken: q.GetViaToken(), Watch: q.GetWatch(), Unrecorded: true}}
			start.replies = newReplies(a, ctx, id, start.record.Id, queue.index.Translation)
			start.pool = pool
			if pool != nil {
				if err := markPoolTurn(tx, id, start.record.GetId(), provider); err != nil {
					return err
				}
			}
			if compact {
				start.record.CompactQueueId = q.GetId()
				start.record.KeepQueuePaused = q.GetKeepQueuePaused()
				data, ok, err := tx.Get(usage, pastID(s.GetAgent(), s.GetNative()))
				if err != nil {
					return err
				}
				if ok {
					if u := currentContext(data, s.GetCompactedMs()); u != nil {
						start.record.BeforeTokens = proto.Int64(u.GetContext())
					}
				}
			}
			if err := a.prepareCompaction(tx, s, start, q, idleEnabled); err != nil {
				return err
			}
			if err := recordSent(tx, id, q.GetSender(), q.GetSentId(), apppb.SentMessage_STATE_STARTED, start.record.GetId()); err != nil {
				return err
			}
			price, err := priceThrough(tx, provider)
			if err != nil {
				return err
			}
			price.record(start.record)
			start.record.Provider = proto.String(providerID(provider))
			start.record.Model = proto.String(s.GetModel())
			start.record.Effort = proto.String(s.GetEffort())
			if start.record.Via, err = viaOf(tx, s); err != nil {
				return err
			}
			if err := a.turnStarted(tx, s, start.record); err != nil {
				return err
			}
			if err := saveTurn(tx, id, start.record); err != nil {
				return err
			}
			return saveSession(tx, s)
		case s.GetState() == apppb.SessionState_SESSION_STATE_IDLE:
			start, err = a.woken(tx, s, agent, procs, &startingAccount)
			if err == nil && start != nil {
				q, loadErr := loadQueue(tx, id)
				if loadErr != nil {
					return loadErr
				}
				start.replies = newReplies(a, ctx, id, start.record.Id, q.index.Translation)
			}
			return err
		}
		if t, ok, err := a.reattaching(tx, s, agent); err != nil || ok {
			start = t
			if err == nil && start != nil {
				q, err := loadQueue(tx, id)
				if err != nil {
					return err
				}
				start.replies = newReplies(a, ctx, id, start.record.Id, q.index.Translation)
			}
			if err == nil && start != nil && start.ref.Provider != nil && isLocalAgentAccount(start.ref.Provider.Kind) {
				a.beginAccountTurnStartForce(start.ref.Provider.ID)
				startingAccount = start.ref.Provider.ID
			}
			return err
		}
		// The agent that ran this turn is gone; its outcome is unknown.
		stopped(s)
		if err := a.returnUnsent(tx, id, true); err != nil {
			return err
		}
		s.LastTurn = outcome(apppb.TurnStatus_TURN_STATUS_INTERRUPTED, "")
		if err := a.abandon(tx, s, s.GetLastTurn()); err != nil {
			return err
		}
		return saveSession(tx, s)
	})
	if deliver != nil {
		deliver(err == nil)
	}
	if err == nil && !waitingForMemory {
		a.mu.Lock()
		delete(a.gated[memoryPressureGate], id)
		a.mu.Unlock()
	}
	if err == nil && seen != nil {
		// Its transcript may be another's now, as after it was taken back.
		a.transcripts.moved(id, sourceOf(transcriptRef(seen)))
	}
	if err == nil && running != nil {
		a.mu.Lock()
		c := pendingChange(running, seen)
		a.mu.Unlock()
		if c != nil {
			a.turns.Go(func() { a.applyChange(ctx, id, running, c) })
		}
	}
	if err == nil && start == nil && running == nil && held != nil && seen.GetState() == apppb.SessionState_SESSION_STATE_IDLE {
		if ask, ok := a.takeStop(id); ok {
			a.turns.Go(func() { a.doStop(ctx, id, ask, held) })
			return nil
		}
	}
	if err == nil && start != nil {
		a.turnTakesProcess(id)
	}
	if err != nil || start == nil {
		if held != nil {
			held.release()
		}
		return err
	}
	if seen.GetCompactWindow() == 0 {
		resolveCompactLaunch(ctx, start.agent, &start.ref)
	}
	start.homeVersion = version
	start.lease = held
	held.startTurn()
	start.ctx, start.cancel = context.WithCancelCause(ctx)
	start.ctx, start.failSteering = turnctx.WithSteeringFailure(start.ctx)
	start.alive.Store(time.Now().UnixNano())
	if hook := a.onBeforeActiveTurn; hook != nil {
		hook(id)
	}
	a.mu.Lock()
	start.steeringClosed = true
	a.active[id] = start
	start.stall = a.stall
	var accountWaiters []string
	if startingAccount != "" {
		accountWaiters = a.endAccountTurnStartLocked(startingAccount)
		startingAccount = ""
	}
	a.mu.Unlock()
	a.wakeAccountOpWaiters(accountWaiters)
	a.turns.Add(2)
	slog.Info("dispatching turn", "agent", seen.GetAgent(), "session", id, "turn", start.record.GetId(), "woken", start.woken, "reattach", start.reattach)
	go a.run(ctx, id, start)
	// Its process now runs with what the turn was given.
	a.pokeProcesses()
	go func() {
		defer a.turns.Done()
		a.watch(start)
	}()
	if start.reattach && seen.GetState() == apppb.SessionState_SESSION_STATE_CANCELLING || a.stopPending(id) {
		// A turn followed again, or begun meanwhile, ends before the
		// process it runs on stops.
		start.cancel(nil)
	}
	return nil
}

// turnProvider is where s's next turn runs: its provider, or where its
// agent's own configuration is off, one standing in, chosen for s from
// now on; refused says why it cannot run, if it cannot.
func (a *App) turnProvider(tx state.Tx, s *apppb.Session) (_ *Provider, refused string, _ error) {
	provider, gone, err := a.provider(tx, s)
	if err != nil {
		return nil, "", err
	}
	if gone {
		return nil, "the provider this session uses was removed or no longer serves its agent: choose another", nil
	}
	if provider != nil && isLocalAgentAccount(provider.Kind) {
		if a.providerSigningIn(provider.ID) {
			return nil, "account is signing in; retry after sign-in finishes", nil
		}
		row, err := loadProvider(tx, provider.ID)
		if isNotFound(err) {
			return nil, "the provider this session uses was removed or no longer serves its agent: choose another", nil
		}
		if err != nil {
			return nil, "", err
		}
		if row.GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
			return nil, "account " + row.GetName() + " is signed out; sign in again to continue", nil
		}
		return provider, "", nil
	}
	off, err := ownOff(tx, s.GetAgent())
	if err != nil || provider != nil || !off {
		return provider, "", err
	}
	if a.supportsAgentAccounts(s.GetAgent()) && (s.GetNative() != "" || s.GetTurns() > 0) {
		return nil, ownOffText(s.GetAgent()), nil
	}
	id, model, err := a.standInFor(tx, s.GetAgent())
	if err != nil {
		return nil, "", err
	}
	if id == "" || a.chooseModel(tx, s, id, model, "") != nil {
		return nil, ownOffText(s.GetAgent()), nil
	}
	provider, _, err = a.provider(tx, s)
	return provider, "", err
}

func (a *App) run(ctx context.Context, id string, t *turn) {
	defer a.turns.Done()
	defer a.releasePendingHandoff(t)
	defer t.cancel(nil)
	if t.lease != nil {
		defer t.lease.release()
	}
	var err error
	folderUnavailable := false
	if !t.reattach {
		err = a.begin(t.ctx, id, t)
	}
	if err == nil && t.removed {
		// Outside the store's lock: git may take a while.
		err = a.restore(t.ctx, id)
	}
	if err == nil && !t.reattach && !t.woken {
		// A turn the agent began is already running there: failing it
		// would leave the agent awake to begin it again, at once.
		err = folder(t.ref.Cwd)
		folderUnavailable = err != nil
	}
	if err == nil {
		err = a.runRecovering(id, t)
	}
	a.finishSteering(t)
	if detached(ctx, t, err) {
		// The agent carries on; the next Node follows the turn.
		a.mu.Lock()
		delete(a.active, id)
		a.mu.Unlock()
		return
	}
	if _, ok := as[Reattacher](t.agent); ok && errors.Is(err, ErrLostTrack) && ctx.Err() == nil && t.ctx.Err() == nil && a.retrack(id) {
		return
	}
	status, msg := apppb.TurnStatus_TURN_STATUS_COMPLETED, ""
	switch {
	case err == nil, errors.Is(err, ErrTurnStopped):
	case errors.Is(err, ErrNoTurn):
		status = apppb.TurnStatus_TURN_STATUS_INTERRUPTED
	case ctx.Err() != nil:
		status = apppb.TurnStatus_TURN_STATUS_INTERRUPTED
	case errors.Is(context.Cause(t.ctx), errStalled):
		status, msg = apppb.TurnStatus_TURN_STATUS_FAILED, stalledMessage(t.stall)
	case t.ctx.Err() != nil:
		status = apppb.TurnStatus_TURN_STATUS_CANCELLED
	default:
		status, msg = apppb.TurnStatus_TURN_STATUS_FAILED, err.Error()
	}
	if status != apppb.TurnStatus_TURN_STATUS_COMPLETED && ctx.Err() == nil {
		// Stopped or failed, its agent asks the engines no more of this
		// turn: what they wait on will not come.
		a.releaseBridges(id, false)
	}
	unconfirmed := t.record.GetUnconfirmedSteer() != 0
	var epoch []byte
	var head uint64
	var said string
	var used *apppb.TurnUsage
	var reading compactReading
	idleAgent, idleCapable := as[IdleCompactor](t.agent)
	var segment LineRange
	var recorded bool
	// A silent plugin can hold either transcript lock. Commit uncertainty
	// without even consulting the cached head, leaving the end unknown.
	if !unconfirmed {
		readCtx, cancelRead := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
		publishErr := a.publish(readCtx, id, t)
		epoch, head, segment = a.transcripts.turnHead(id)
		if len(t.record.GetMessages()) > 0 {
			said = a.lastSaid(readCtx, id, t.record, epoch, head)
		}
		if idleCapable {
			reading.measure(readCtx, idleAgent, t, epoch, segment)
			if publishErr != nil {
				reading.tokens = 0
			}
		}
		used = a.turnUsage(readCtx, id, t.record, epoch, head)
		if idleCapable {
			reading.resolveWindow(readCtx, t.agent, t.ref)
		}
		recorded = t.record.GetStartedMs() != 0 && a.transcripts.userSince(id, t.record.GetEpoch(), t.record.GetStart())
		cancelRead()
	}
	code := failureCode(err)
	if folderUnavailable {
		code = "folder_unavailable"
	}
	if t.followingPool && (status == apppb.TurnStatus_TURN_STATUS_FAILED || status == apppb.TurnStatus_TURN_STATUS_INTERRUPTED) {
		msg = poolRecoveryPaused
	}
	if t.pool != nil {
		if unconfirmed {
			t.notePoolAttempt("steering_unconfirmed")
		} else {
			t.notePoolAttempt(status.String())
		}
	}
	if t.pool != nil && status == apppb.TurnStatus_TURN_STATUS_FAILED {
		msg = "Execution uncertain, pool paused without replay"
		if !t.submitted.Load() {
			switch {
			case errors.Is(err, ErrBeforeNoBalance):
				msg = "Insufficient balance, pool paused with no eligible retry"
			case errors.Is(err, ErrBeforeRevoked):
				msg = "Credential revoked, pool paused with no eligible retry"
			case errors.Is(err, ErrBeforeLimited):
				msg = "Rate limited, pool paused with no eligible retry"
			case code != "":
				msg = code + ", pool paused"
			}
		}
	}
	if unconfirmed {
		status, msg, code, err = apppb.TurnStatus_TURN_STATUS_FAILED, ErrSteerUnconfirmed.Error(), "", ErrSteerUnconfirmed
	}
	if status == apppb.TurnStatus_TURN_STATUS_FAILED && t.record.GetUnrecorded() && !recorded && !t.record.GetCompaction() {
		slog.Warn("turn failed without a transcript message", "session", id, "turn", t.record.GetId(), "code", code, "reason", unrecordedNotice(code))
	}
	// A holder can be discovered after the queue's initial check. Only a
	// definite pre-submission refusal may return to the head at timeout.
	restore := errors.Is(err, ErrEarlierWork) && status == apppb.TurnStatus_TURN_STATUS_FAILED &&
		t.entry != nil && !t.record.GetCompaction() && !t.submitted.Load() && !recorded
	login := turnLogin(status, used, err)
	signedOut := errors.Is(err, ErrSignedOut) && t.ref.Provider == nil
	accountExpired := errors.Is(err, ErrOAuthExpired) && t.ref.Provider != nil && isLocalAgentAccount(t.ref.Provider.Kind)
	var agentID string
	var cancelExpiredPlan bool
	// Before the end commits, so that whoever sees the session idle finds
	// nothing of the turn still live.
	if a.liveLogs.end(id, t) {
		a.liveChanged(id)
	}
	var policy *autocompact.Policy
	if idleCapable {
		policy = a.activeCompactPolicy(ctx)
	}
	committed := a.recordEnd(ctx, id, t, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		agentID = s.GetAgent()
		cancelling := s.GetState() == apppb.SessionState_SESSION_STATE_CANCELLING
		paused := unconfirmed || t.record.GetKeepQueuePaused()
		stopped(s)
		s.LastTurn = outcome(status, msg)
		if t.ref.ResetEffort && t.effortReset.Load() && status == apppb.TurnStatus_TURN_STATUS_COMPLETED && s.GetModel() == t.ref.Model {
			s.ResetEffort = false
		}
		if status == apppb.TurnStatus_TURN_STATUS_FAILED {
			s.LastTurn.Code = code
		}
		s.QuietSinceMs, s.StopAtMs = 0, 0
		ended(t.record, s.GetLastTurn(), epoch, head)
		if err := t.replies.remember(tx, t.record); err != nil {
			return err
		}
		t.record.Usage, t.record.Unrecorded = used, t.record.GetUnrecorded() && !recorded
		if idleCapable {
			if t.record.CompactStartByte != nil && t.record.End != nil {
				t.record.CompactEndByte = proto.Int64(segment.To)
			}
			if err := reading.finishPolicy(tx, s, t.record); err != nil {
				return err
			}
		}
		compactRecords(s, t.record, reading)
		s.LastCompacted = t.record.GetCompaction() && status == apppb.TurnStatus_TURN_STATUS_COMPLETED
		if s.LastCompacted {
			if err := recordSent(tx, id, t.record.GetSender(), t.record.GetSentId(), apppb.SentMessage_STATE_COMPACTED, t.record.GetId()); err != nil {
				return err
			}
		}

		// A turn failed for a passing reason resumes later, still carrying
		// its asks; it is the user's to stop. One stopped at a plan limit
		// goes on once it resets only if the user asks.
		// A folder path can contain a service error such as "503".
		carried := t.record.GetMessages()
		if restore && !cancelling {
			carried = nil
			paused = true
		} else if t.pool == nil && !t.followingPool && !t.afterAccountSwitch && status == apppb.TurnStatus_TURN_STATUS_FAILED && !folderUnavailable &&
			!t.record.GetCompaction() && !cancelling && !t.woken && !t.submitted.Load() && !t.recoveredTransient &&
			!errors.Is(err, ErrTransient) && a.retryLater(s, t.retry, msg, carried) {
			s.LastTurn.Continued = true
			carried = nil
		} else if status == apppb.TurnStatus_TURN_STATUS_FAILED && !unconfirmed {
			markLimited(s.LastTurn, t)
		}
		if err := t.saveRecord(tx, id); err != nil {
			return err
		}
		// The detailed error is local. A reply may go to another Node.
		why := msg
		if folderUnavailable {
			why = folderUnavailableNotice
		}
		if err := a.settleCarried(tx, id, carried, status, said, why); err != nil {
			return err
		}
		// The agent's own configuration turned out not to sign in: what
		// offers it no longer does.
		if signedOut {
			if err := a.markAgentState(tx, s.GetAgent(), apppb.AgentState_AGENT_STATE_SIGNED_OUT, ""); err != nil {
				return err
			}
		}
		if accountExpired {
			var changed bool
			if changed, err = a.markLocalAccountExpired(tx, s.GetAgent(), t.ref.Provider.ID, t.homeVersion); err != nil {
				return err
			}
			cancelExpiredPlan = changed
		}
		if !signedOut && !accountExpired && !t.planless && !t.record.GetCompaction() && login != apppb.PlanLogin_STATUS_UNSPECIFIED {
			if err := recordLogin(tx, agentID, t.ref.Provider, t.homeVersion, t.record.GetStartedMs(), login); err != nil {
				return err
			}
		}
		// What the turn did not take yet waits first for the next.
		if err := a.returnUnsent(tx, id, cancelling || status != apppb.TurnStatus_TURN_STATUS_COMPLETED); err != nil {
			return err
		}
		if restore && !cancelling {
			q, err := loadQueue(tx, id)
			if err != nil {
				return err
			}
			q.withSession = true
			for _, step := range q.index.Flow {
				if step.Entry == t.entry.Id {
					step.Turn = ""
				}
			}
			// Keep the user's draft and re-check settings if earlier work restored it.
			a.rebindDraft(q, t.entry)
			if err := q.restore([]*apppb.QueuedMessage{t.entry}); err != nil {
				return err
			}
		}
		// Cancellation may commit after the agent returned success.
		completed := status == apppb.TurnStatus_TURN_STATUS_COMPLETED
		if completed && t.afterAccountSwitch {
			a.clearAccountSwitched(id)
		}
		if cancelling || paused || completed {
			advance := !paused && ctx.Err() == nil && (completed || status == apppb.TurnStatus_TURN_STATUS_CANCELLED)
			if err := a.finishQueue(tx, s, cancelling || paused, advance); err != nil {
				return err
			}
		}
		if policy != nil && !paused && !cancelling && completed && ctx.Err() == nil && t.ctx.Err() == nil {
			if err := a.idleCompact(tx, s, t, reading, policy); err != nil {
				return err
			}
		}
		if err := a.finishTurn(tx, s, t.record); err != nil {
			return err
		}
		if t.record.GetCompaction() && status == apppb.TurnStatus_TURN_STATUS_COMPLETED {
			s.CompactedMs = t.record.GetEndedMs()
			if err := a.sessionCompacted(tx, s, t); err != nil {
				return err
			}
		}
		return saveSession(tx, s)
	})
	if committed && t.record.End != nil {
		t.replies.recorded(t.record, t.record.Epoch, t.record.GetEnd(), true)
	}
	if cancelExpiredPlan {
		a.plans.cancel(t.ref.Provider.ID)
	}
	// What the turn used of its agent's own plan or local account's plan may be worth reading.
	if committed && !unconfirmed && agentID != "" && t.ref.Provider == nil {
		a.readPlanAfterTurn(ctx, id, agentID, t.homeVersion)
	} else if committed && !unconfirmed && !accountExpired && agentID != "" && t.ref.Provider != nil && isLocalAgentAccount(t.ref.Provider.Kind) {
		a.readAccountPlanAfterTurn(ctx, id, agentID, t.ref.Provider, t.homeVersion)
	}
	if a.stopAsked(id) {
		// Its process stops now the turn has ended.
		a.touch(id)
	}
	// One the agent began that failed may have left it awake to begin it
	// again: its next news, not this end, follows it.
	if _, ok := as[Waker](t.agent); ok && (!t.woken || status != apppb.TurnStatus_TURN_STATUS_FAILED) {
		// The agent may have begun a turn of its own as this one ended.
		a.touch(id)
	}
}

// recordEnd removes the active turn with its end, restoring it if the
// write fails. Each retry has its own budget, independent of the transcript.
func (a *App) recordEnd(ctx context.Context, id string, t *turn, write func(state.Tx) error) bool {
	for {
		endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
		err := a.srv.Update(endCtx, func(tx state.Tx) error {
			// Under the store's write lock, so no step sees an idle session
			// with its previous turn still active.
			a.mu.Lock()
			delete(a.active, id)
			delete(a.retracks, id)
			a.mu.Unlock()
			return write(tx)
		})
		cancel()
		if err == nil {
			return true
		}
		slog.Error("recording turn end failed", "session", id, "err", err)
		a.mu.Lock()
		current := a.active[id]
		if current == nil {
			a.active[id] = t
		}
		a.mu.Unlock()
		if current != nil && current != t {
			// Another look has already taken over recovery of the turn.
			return false
		}
		if ctx.Err() != nil {
			// The next Node recovers the still-running record.
			return false
		}
		timer := time.NewTimer(retrackAfter)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
		if ctx.Err() != nil {
			return false
		}
	}
}

// publish tells transcript followers about items the agent has written
// since the last call, and drops them from the live log.
func (a *App) publish(ctx context.Context, id string, t *turn) error {
	landed, err := a.transcripts.refresh(ctx, id)
	if err != nil || len(landed) == 0 {
		return err
	}
	if t.replies != nil && t.record.GetStartedMs() != 0 {
		epoch, head := a.transcripts.head(id)
		t.replies.recorded(t.record, epoch, head, false)
	}
	a.transcriptChanged(id)
	a.pokeLedger()
	a.pokeSearch()
	a.pokeScan()
	if err := a.markRecorded(ctx, id, t); err != nil {
		return err
	}
	if a.liveLogs.drop(id, t, landed...) {
		a.liveChanged(id)
	}
	return nil
}

func isNotFound(err error) bool {
	var r *state.Rejection
	return errors.As(err, &r) && r.Code == "not_found"
}

// folder checks that a session's directory is there to start its agent
// in: one moved or renamed would otherwise fail as if the agent were
// missing.
func folder(dir string) error {
	if dir == "" {
		return nil
	}
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("this conversation's folder %s is gone: it was moved, renamed or deleted", dir)
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("this conversation's folder %s is not a folder", dir)
	}
	return nil
}
