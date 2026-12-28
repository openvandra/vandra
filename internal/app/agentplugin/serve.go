package agentplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Protocol is the version of the agent plugin protocol spoken here.
const Protocol = 3

// pruneWait bounds the reverse call the plugin makes while pruning to ask
// the Node which sessions have background tasks running.
const pruneWait = 2 * time.Second

// Open makes the agent a plugin serves once the Node has said how, in
// init: an error says the agent cannot run here, as when it is not
// installed.
type Open func(ctx context.Context, init Init) (app.Agent, error)

// The capabilities a plugin declares, by the optional interface its
// agent has.
const (
	capTerminalTitle      = "terminal_title"
	capTerminalStream     = "terminal_stream"
	capModels             = "models"
	capDiscoverModels     = "discoverModels"
	capSessionModels      = "session_models"
	capOwnProviders       = "own_providers"
	capCommands           = "commands"
	capAccount            = "account"
	capSteer              = "steer"
	capCompact            = "compact"
	capCompactNoModel     = "compact-without-chat-model"
	capIdleCompact        = "idle-compact"
	capCompactGuide       = "compactInstructions"
	capUsage              = "usage"
	capContextWindows     = "context-windows"
	capLinewise           = "usage-linewise"
	capTitles             = "titles"
	capReattach           = "reattach"
	capReceipts           = "receipts"
	capSubagent           = "subagent"
	capSubagentState      = "subagent-state"
	capSubagentModel      = "subagent-model"
	capEngine             = "engine"
	capPermit             = "permission"
	capInstall            = "installed"
	capShared             = "shared"
	capTasking            = "tasking"
	capWaker              = "waker"
	capDormant            = "dormant"
	capArchiveStop        = "stop-for-archive"
	capCheckWakes         = "check-wakes"
	capPrune              = "prune"
	capRecord             = "command-output"
	capCommandStop        = "command-stop"
	capCommandPorts       = "command-ports"
	capSignIn             = "sign_in"
	capResting            = "resting"
	capRestrict           = "restricts"
	capRunning            = "processes"
	capStops              = "stops"
	capSettles            = "settles"
	capHolds              = "holds"
	capClaudeMemory       = "claude_auto_memory"
	capFork               = "fork"
	capPlanLimits         = "plan_limits"
	capForkPoints         = "fork_points"
	capAgentAccounts      = "agent_accounts"
	capAgentAccountSwitch = "agent_account_switch"
)

// capabilities are all of the above: the ones a Node knows.
var capabilities = []string{
	capTerminalTitle, capTerminalStream, capModels, capDiscoverModels, capOwnProviders, capCommands, capAccount, capSteer, capCompact, capCompactNoModel,
	capCompactGuide, capIdleCompact, capUsage, capContextWindows, capLinewise, capTitles, capReattach, capReceipts, capSubagent,
	capSubagentState, capSubagentModel, capEngine, capPermit, capInstall, capShared, capTasking, capWaker, capDormant,
	capArchiveStop, capCheckWakes, capPrune, capRecord, capCommandStop, capCommandPorts, capSignIn, capResting,
	capRestrict, capRunning, capStops, capSettles, capHolds, capClaudeMemory, capFork, capPlanLimits, capForkPoints,
	capAgentAccounts, capSessionModels, capAgentAccountSwitch,
}

// Serve runs agent, made by open, as a plugin speaking on r and w, the
// Node's end of its standard input and output, until the Node stops.
func Serve(open Open, r io.Reader, w io.Writer) error {
	s := &server{open: open}
	s.c = newConn(r, w, s.handle)
	err := s.c.run()
	s.closeAgent()
	if errors.Is(err, ErrStopped) {
		return nil
	}
	return err
}

// closeAgent ends the served agent where it keeps one, as the Node told
// it to by closing its input; where the Node asked it to detach first, it
// lets go of its sessions for the next Node rather than end them.
func (s *server) closeAgent() {
	s.mu.Lock()
	a, detach := s.agent, s.detach
	s.mu.Unlock()
	if d, ok := a.(interface{ Detach() }); ok && detach {
		d.Detach()
		return
	}
	if c, ok := a.(interface{ Close() }); ok {
		c.Close()
	}
}

type server struct {
	generation []byte
	open       Open
	c          *conn

	mu        sync.Mutex
	agent     app.Agent
	detach    bool
	terminals sync.Map // out id → app.TerminalStream
}

func (s *server) current() (app.Agent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agent == nil {
		return nil, errors.New("agentplugin: not initialized")
	}
	return s.agent, nil
}

func (s *server) handle(ctx context.Context, method string, params json.RawMessage) (proto.Message, error) {
	if method == "initialize" {
		return s.initialize(ctx, params)
	}
	a, err := s.current()
	if err != nil {
		return nil, err
	}
	switch method {
	case "turn":
		var in apppb.PluginTurn
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		out := &output{c: s.c, out: in.GetOut()}
		err := a.Turn(ctx, sessionIn(in.GetSession()), promptIn(in.GetPrompt()), out)
		if out.submitted.Load() && refusedBeforeSubmission(err) {
			return nil, errors.New("agent reported a rejection after submission")
		}
		return &apppb.PluginTurnResult{EffortReset: out.effortReset.Load()}, err
	case "terminal_title":
		var in apppb.PluginTerminalTitleRequest
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		if namer, ok := a.(app.TerminalNamer); ok {
			conversation, title := namer.TerminalTitle(ctx, int(in.Pid), in.Conversation)
			return &apppb.PluginTerminalTitle{Conversation: conversation, Title: title}, nil
		}
		return nil, errors.New("terminal titles unavailable")
	case "terminal-attach":
		var in apppb.PluginTerminalAttach
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.serveTerminalAttach(ctx, a, &in)
	case "terminal-input":
		var in apppb.PluginTerminalInput
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.serveTerminalInput(ctx, &in)
	case "terminal-resize":
		var in apppb.PluginTerminalResize
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.serveTerminalResize(ctx, &in)
	case "terminal-release":
		var in apppb.PluginTerminalRelease
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.serveTerminalRelease(ctx, &in)
	case "terminal-focus":
		var in apppb.PluginTerminalFocus
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.serveTerminalFocus(ctx, &in)
	case "terminal-facts":
		var in apppb.PluginTerminalFacts
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.serveTerminalFacts(ctx, &in)
	case "terminal-put":
		var in apppb.PluginTerminalPut
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.serveTerminalPut(ctx, &in)
	case "terminal-stop":
		var in apppb.PluginTerminalStop
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return s.serveTerminalStop(ctx, &in)
	case "transcript":
		var in apppb.PluginSessionRef
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return transcriptOut(a.Transcript(sessionIn(&in))), nil
	case "read":
		var in apppb.PluginRead
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return read(a, &in)
	case "stream":
		var in apppb.PluginStream
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		return nil, stream(ctx, s.c, a, &in)
	case "history":
		var in apppb.PluginHistoryRequest
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		past, err := a.History(ctx, int(in.GetLimit()))
		out := &apppb.PluginHistory{}
		for _, p := range past {
			out.Sessions = append(out.Sessions, pastOut(p))
		}
		return out, err
	case "plan-limits":
		var in apppb.PluginPlanRead
		if err := decode(params, &in); err != nil {
			return nil, err
		}
		if in.GetProvider() != nil {
			if aa, ok := a.(app.AgentAccounts); ok && aa.AgentAccounts() {
				windows, err := aa.AccountPlanLimits(ctx, providerIn(in.GetProvider()), in.GetAfterTurn())
				var later *app.PlanLater
				if errors.As(err, &later) {
					delay := min(max(later.After, time.Millisecond), time.Hour)
					return &apppb.PluginLimits{LaterMs: (delay + time.Millisecond - 1).Milliseconds()}, nil
				}
				return &apppb.PluginLimits{Windows: windows}, err
			}
			return nil, errors.New("agent accounts are unsupported")
		}
		if r, ok := a.(app.PlanReader); ok {
			windows, err := r.PlanLimits(ctx, in.GetAfterTurn())
			var later *app.PlanLater
			if errors.As(err, &later) {
				delay := min(max(later.After, time.Millisecond), time.Hour)
				return &apppb.PluginLimits{LaterMs: (delay + time.Millisecond - 1).Milliseconds()}, nil
			}
			return &apppb.PluginLimits{Windows: windows}, err
		}
	case "account-probe":
		if aa, ok := a.(app.AgentAccounts); ok && aa.AgentAccounts() {
			var in apppb.PluginAccountProbe
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return aa.AccountProbe(ctx, in.GetProvider(), in.GetDiscover())
		}
	case "account-sign-in":
		if aa, ok := a.(app.AgentAccounts); ok && aa.AgentAccounts() {
			var in apppb.PluginAccountSignIn
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return aa.AccountSignIn(ctx, in.GetProvider(), in.GetExpectedEmail(), func(chCtx context.Context, ch app.SignInChallenge) (string, error) {
				out := &apppb.PluginSignInChallenge{Out: in.GetOut(), Url: ch.URL, Code: ch.Code}
				if !ch.Expires.IsZero() {
					out.ExpiresMs = ch.Expires.UnixMilli()
				}
				var got apppb.PluginSignInCode
				if err := s.c.call(chCtx, "output/account-sign-in", out, &got); err != nil {
					return "", err
				}
				return got.GetCode(), nil
			})
		}
	case "account-delete":
		if aa, ok := a.(app.AgentAccounts); ok && aa.AgentAccounts() {
			var in apppb.PluginAccountRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return &apppb.PluginEmpty{}, aa.AccountDelete(ctx, in.GetProvider())
		}
	case "account-transfer":
		if asw, ok := a.(app.AccountSwitcher); ok && asw.AgentAccounts() && asw.AccountSwitchSupported() {
			var in apppb.PluginAccountTransfer
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return &apppb.PluginEmpty{}, asw.AccountTransfer(ctx, in.GetNative(), in.GetFromProvider(), in.GetToProvider())
		}
	case "account-transfer-finish":
		if asw, ok := a.(app.AccountSwitcher); ok && asw.AgentAccounts() && asw.AccountSwitchSupported() {
			var in apppb.PluginAccountTransferFinish
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return &apppb.PluginEmpty{}, asw.AccountTransferFinish(ctx, in.GetNative(), in.GetFromProvider(), in.GetToProvider(), in.GetCommit())
		}
	case "account-models":
		if source, ok := a.(app.SessionModelSource); ok {
			var in apppb.PluginAccountRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			models, err := source.AccountModels(ctx, in.GetProvider())
			return &apppb.PluginModels{Models: models}, err
		}
	case "discoverModels":
		if d, ok := a.(app.ModelDiscoverer); ok {
			return &apppb.PluginEmpty{}, d.DiscoverModels(ctx)
		}
	case capContextWindows:
		if w, ok := a.(app.ContextWindowResolver); ok {
			var in apppb.PluginContextWindows
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			windows, err := w.ContextWindows(ctx, in.GetEntries())
			return &apppb.PluginContextWindows{Windows: windows}, err
		}
	case "models":
		if c, ok := a.(app.ModelCataloger); ok {
			return c.ModelCatalog(ctx)
		}
		if m, ok := a.(app.Modeled); ok {
			models, err := m.Models(ctx)
			return &apppb.PluginModels{Models: models}, err
		}
	case "commands":
		if c, ok := a.(app.Commanded); ok {
			list, err := c.Commands(ctx)
			return &apppb.PluginCommands{Commands: list}, err
		}
	case "account":
		if c, ok := a.(app.Accounted); ok {
			account, restrictions, err := c.Account(ctx)
			return &apppb.PluginAccount{Account: account, Restrictions: restrictions}, err
		}
	case "steer":
		if st, ok := a.(app.Steerer); ok {
			var in apppb.PluginSteer
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, st.Steer(ctx, sessionIn(in.GetSession()), promptIn(in.GetPrompt()))
		}
	case "compact":
		if c, ok := a.(app.Compactor); ok {
			var in apppb.PluginCompact
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			out := &output{c: s.c, out: in.GetOut()}
			if in.GetInstructions() != "" {
				ic, ok := c.(app.InstructedCompactor)
				if !ok {
					return nil, errors.New("custom compaction instructions are unsupported")
				}
				return nil, ic.CompactWithInstructions(ctx, sessionIn(in.GetSession()), out, in.GetInstructions())
			}
			return nil, c.Compact(ctx, sessionIn(in.GetSession()), out)
		}
	case "reattach":
		if r, ok := a.(app.Reattacher); ok {
			var in apppb.PluginReattach
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, r.Reattach(ctx, sessionIn(in.GetSession()), &output{c: s.c, out: in.GetOut()})
		}
	case "subagent":
		if d, ok := a.(app.Delegating); ok {
			var in apppb.PluginSubagentRequest
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			if in.GetModelOnly() {
				if reader, ok := a.(app.SubagentModeling); ok {
					model, err := reader.SubagentModel(ctx, sessionIn(in.GetSession()), in.GetCall())
					return &apppb.PluginSubagentResult{Model: model}, err
				}
				return nil, fmt.Errorf("subagent model is not supported")
			}
			if in.GetStateOnly() {
				if tracker, ok := a.(app.SubagentTracking); ok {
					state, err := tracker.SubagentState(ctx, sessionIn(in.GetSession()), in.GetCall())
					return &apppb.PluginSubagentResult{State: state}, err
				}
				return nil, fmt.Errorf("subagent state is not supported")
			}
			items, found, err := d.Subagent(ctx, sessionIn(in.GetSession()), in.GetCall())
			return &apppb.PluginSubagentResult{Items: items, Ok: found}, err
		}
	case "prepare-rewind":
		if f, ok := a.(app.Forking); ok {
			var in apppb.PluginSessionRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, f.PrepareRewind(sessionIn(&in))
		}
	case "check-fork":
		if f, ok := a.(app.ForkChecker); ok {
			var in apppb.PluginSessionRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, f.CheckFork(sessionIn(&in))
		}
	case "stop-resting":
		if r, ok := a.(app.Resting); ok {
			return nil, r.StopResting(ctx)
		}
	case capArchiveStop:
		if stopper, ok := a.(app.ArchiveStopper); ok {
			var session apppb.PluginSessionRef
			if err := decode(params, &session); err != nil {
				return nil, err
			}
			return nil, stopper.StopForArchive(ctx, sessionIn(&session))
		}
	case capCheckWakes:
		if checker, ok := a.(app.WakesChecker); ok {
			var session apppb.PluginSessionRef
			if err := decode(params, &session); err != nil {
				return nil, err
			}
			return nil, checker.CheckWakes(ctx, sessionIn(&session))
		}
	case "stop-session", "start-session":
		if st, ok := a.(app.Stopping); ok {
			var in apppb.PluginSessionRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			if method == "stop-session" {
				return nil, st.StopSession(ctx, sessionIn(&in))
			}
			return nil, st.StartSession(ctx, sessionIn(&in))
		}
	case "sign-in":
		if si, ok := a.(app.SignIner); ok {
			var in apppb.PluginSignIn
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			signedIn, problem, err := si.SignIn(ctx, func(ch app.SignInChallenge) error {
				out := &apppb.PluginSignInChallenge{Out: in.GetOut(), Url: ch.URL, Code: ch.Code}
				if !ch.Expires.IsZero() {
					out.ExpiresMs = ch.Expires.UnixMilli()
				}
				return s.c.call(ctx, "output/sign-in", out, nil)
			})
			return &apppb.PluginSignInResult{SignedIn: signedIn, Problem: problem}, err
		}
	case "command-ports":
		if listener, ok := a.(app.CommandPortReporter); ok {
			var in apppb.PluginCommandPortsRequest
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			ports, err := listener.CommandPorts(ctx, sessionIn(in.GetSession()), in.GetTasks())
			return &apppb.PluginCommandPorts{Ports: ports}, err
		}
	case "command-stop":
		if st, ok := a.(app.CommandStopping); ok {
			var in apppb.PluginStopCommand
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, st.StopCommand(ctx, sessionIn(in.GetSession()), in.GetTask(), in.GetRun())
		}
	case "command-output":
		if r, ok := a.(app.Recording); ok {
			var in apppb.PluginCommandOutputRequest
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			p, found, err := r.CommandOutput(ctx, sessionIn(in.GetSession()), in.GetTask(), in.GetAt(), int(in.GetMax()))
			return &apppb.PluginCommandOutput{Data: p.Data, At: p.At, Size: p.Size, Ok: found, StopRun: p.StopRun}, err
		}
	case "serve":
		if e, ok := a.(app.Engine); ok {
			var in apppb.PluginServe
			err := decode(params, &in)
			clear(params)
			defer clear(in.GetTurn().GetSealKey())
			if err != nil {
				return nil, err
			}
			send := func(ev *apppb.BridgeEvent) error {
				return s.c.call(ctx, "output/bridge", &apppb.PluginBridgeEvent{Out: in.GetOut(), Event: ev}, nil)
			}
			if !s.accepts(in.Attest) {
				return nil, send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, Message: "protection changed"}}})
			}
			caller := app.BridgeCaller{Node: in.GetCaller(), GrantID: in.GetGrantId(), Session: in.GetSession(),
				Limits: func(ctx context.Context, windows []*apppb.LimitWindow) error {
					return s.c.call(ctx, "output/bridge-limits", &apppb.PluginLimits{Out: in.GetOut(), Windows: windows}, nil)
				}}
			return nil, e.Serve(ctx, caller, providerIn(in.GetProvider()), in.GetTurn(), send)
		}
	case "release":
		if e, ok := a.(app.Engine); ok {
			var in apppb.PluginRelease
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, e.Release(ctx, in.GetSession(), in.GetEnded())
		}
	case "set-permission":
		if pc, ok := a.(app.PermissionChanger); ok {
			var in apppb.PluginSessionRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, pc.SetPermission(ctx, sessionIn(&in))
		}
	case "installed":
		if i, ok := a.(app.Installed); ok {
			return &apppb.PluginInstalled{Installed: i.Installed()}, nil
		}
	case "elsewhere":
		if sh, ok := a.(app.Shared); ok {
			list, err := sh.Elsewhere(ctx)
			return outsideOut(list), err
		}
	case "take-over":
		if sh, ok := a.(app.Shared); ok {
			var in apppb.PluginTakeOver
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, sh.TakeOver(ctx, in.GetNative())
		}
	case "live":
		if tk, ok := a.(app.Tasking); ok {
			live, err := tk.Live(ctx)
			return liveOut(live), err
		}
	case "dormant":
		if d, ok := a.(app.Dormancy); ok {
			var in apppb.PluginSessionRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return &apppb.PluginDormant{Dormant: d.Dormant(ctx, sessionIn(&in))}, nil
		}
	case "awake":
		if w, ok := a.(app.Waker); ok {
			var in apppb.PluginSessionRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return &apppb.PluginAwake{Awake: w.Awake(sessionIn(&in))}, nil
		}
	case "follow-woken":
		if w, ok := a.(app.Waker); ok {
			var in apppb.PluginFollowWoken
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			return nil, w.FollowWoken(ctx, sessionIn(in.GetSession()), &output{c: s.c, out: in.GetOut()})
		}
	case "woken":
		if w, ok := a.(app.Waker); ok {
			w.Woken(func(id string) { s.c.notify("woke", &apppb.PluginWoke{Id: id}) })
			return &apppb.PluginEmpty{}, nil
		}
	case "holds":
		if h, ok := a.(app.Holder); ok {
			var in apppb.PluginSessionRef
			if err := decode(params, &in); err != nil {
				return nil, err
			}
			held, err := h.Held(ctx, sessionIn(&in))
			return &apppb.PluginHolds{Holds: held}, err
		}
	case "settles":
		if st, ok := a.(app.Settler); ok {
			st.Settles(func(id string) { s.c.notify("settled", &apppb.PluginSettled{Id: id}) })
			return &apppb.PluginEmpty{}, nil
		}
	case "prune":
		if pr, ok := a.(app.Pruner); ok {
			pr.PruneAround(func(id string) (bool, bool) {
				// Reads the Node's cached task state: a short, bounded
				// round-trip the agent may make while pruning. Unanswered,
				// it is not known.
				tctx, cancel := context.WithTimeout(context.Background(), pruneWait)
				defer cancel()
				var got apppb.PluginTasked
				if err := s.c.call(tctx, "prune/tasked", &apppb.PluginPruneQuery{Id: id}, &got); err != nil {
					return false, false
				}
				return got.GetTasked(), got.GetKnown()
			})
			return &apppb.PluginEmpty{}, nil
		}
	case "processes":
		if r, ok := a.(app.Running); ok {
			got, err := r.Processes(ctx)
			out := &apppb.PluginProcesses{}
			for id, p := range got {
				row := &apppb.PluginProcess{Id: id, Pid: int64(p.Pid), Carries: p.Carries, Tasks: p.Tasks, Wakes: p.Wakes,
					Wakeups: p.Wakeups, MoreWakeups: uint32(p.MoreWakeups), WakeupsStale: p.WakeupsStale, Idle: p.Idle}
				if p.ProviderKnown {
					row.Provider = proto.String(p.Provider)
				}
				out.Processes = append(out.Processes, row)
			}
			return out, err
		}
	case "detach":
		// What to let go of may take asking the Node, which can answer
		// only until it closes the plugin's input.
		if d, ok := a.(interface{ PrepareDetach() }); ok {
			d.PrepareDetach()
		}
		s.mu.Lock()
		s.detach = true
		s.mu.Unlock()
		return &apppb.PluginEmpty{}, nil
	case "ledger":
		if m, ok := a.(app.Metered); ok {
			files, err := m.Ledger(ctx)
			out := &apppb.PluginLedger{}
			for _, f := range files {
				out.Files = append(out.Files, &apppb.PluginLedgerFile{Path: f.Path, Native: f.Native, Main: f.Main})
			}
			return out, err
		}
	}
	return nil, fmt.Errorf("%w: %s", errNotFound, method)
}

func (s *server) initialize(ctx context.Context, params json.RawMessage) (proto.Message, error) {
	var in apppb.PluginInitialize
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if in.GetProtocol() != Protocol {
		return nil, fmt.Errorf("agentplugin: protocol %d, not %d", in.GetProtocol(), Protocol)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agent != nil {
		return nil, errors.New("agentplugin: already initialized")
	}
	searchPath(in.GetPath())
	a, err := s.open(ctx, Init{LegacyIDs: in.LegacyIds, Dir: in.GetDir(), Program: in.GetProgram(), Path: in.GetPath(), Version: in.GetVersion()})
	if err != nil {
		return nil, err
	}
	s.agent = a
	out := info(a)
	s.identify(out)
	return out, nil
}

// info is what a says of itself.
func info(a app.Agent) *apppb.PluginInfo {
	out := &apppb.PluginInfo{Protocol: Protocol, Permissions: a.Permissions()}
	if instructions, ok := a.(app.BridgeInstructions); ok {
		out.BridgeGlobalInstructions = instructions.BridgeGlobalInstructions()
	}
	has := func(ok bool, name string) {
		if ok {
			out.Capabilities = append(out.Capabilities, name)
		}
	}
	_, discovers := a.(app.ModelDiscoverer)
	has(discovers, capDiscoverModels)
	_, learns := a.(app.SessionModelSource)
	has(learns, capSessionModels)
	_, plans := a.(app.PlanReader)
	has(plans, capPlanLimits)
	_, models := a.(app.Modeled)
	has(models, capModels)
	_, ownProviders := a.(app.ModelCataloger)
	has(ownProviders, capOwnProviders)
	_, commands := a.(app.Commanded)
	has(commands, capCommands)
	_, account := a.(app.Accounted)
	has(account, capAccount)
	_, restricts := a.(app.Restricting)
	has(restricts, capRestrict)
	_, steer := a.(app.Steerer)
	has(steer, capSteer)
	_, compact := a.(app.Compactor)
	has(compact, capCompact)
	_, independent := a.(app.ModelIndependentCompactor)
	has(independent, capCompactNoModel)
	_, idle := a.(app.IdleCompactor)
	has(idle, capIdleCompact)
	_, instructed := a.(app.InstructedCompactor)
	has(instructed, capCompactGuide)
	_, usage := a.(app.Metered)
	has(usage, capUsage)
	_, linewise := a.(app.Linewise)
	has(linewise, capLinewise)
	_, windows := a.(app.ContextWindowResolver)
	has(windows, capContextWindows)
	_, titles := a.(app.Titled)
	has(titles, capTitles)
	_, reattach := a.(app.Reattacher)
	has(reattach, capReattach)
	_, receipts := a.(app.Receipting)
	has(reattach && receipts, capReceipts)
	_, subagent := a.(app.Delegating)
	has(subagent, capSubagent)
	_, subagentModel := a.(app.SubagentModeling)
	has(subagentModel, capSubagentModel)
	_, subagentState := a.(app.SubagentTracking)
	has(subagentState, capSubagentState)
	_, engine := a.(app.Engine)
	has(engine, capEngine)
	_, permit := a.(app.PermissionChanger)
	has(permit, capPermit)
	_, install := a.(app.Installed)
	has(install, capInstall)
	_, shared := a.(app.Shared)
	has(shared, capShared)
	_, tasking := a.(app.Tasking)
	has(tasking, capTasking)
	_, waker := a.(app.Waker)
	has(waker, capWaker)
	_, dormant := a.(app.Dormancy)
	has(dormant, capDormant)
	_, archiveStop := a.(app.ArchiveStopper)
	has(archiveStop, capArchiveStop)
	_, checkWakes := a.(app.WakesChecker)
	has(checkWakes, capCheckWakes)
	_, prune := a.(app.Pruner)
	has(prune, capPrune)
	_, record := a.(app.Recording)
	has(record, capRecord)
	_, commandStop := a.(app.CommandStopping)
	has(record && commandStop, capCommandStop)
	_, signIn := a.(app.SignIner)
	has(signIn, capSignIn)
	_, resting := a.(app.Resting)
	has(resting, capResting)
	_, running := a.(app.Running)
	has(running, capRunning)
	_, settler := a.(app.Settler)
	has(settler, capSettles)
	_, holder := a.(app.Holder)
	has(holder, capHolds)
	_, ports := a.(app.CommandPortReporter)
	has(running && ports, capCommandPorts)
	_, stops := a.(app.Stopping)
	has(stops, capStops)
	_, memory := a.(app.ClaudeMemory)
	has(memory, capClaudeMemory)
	_, forking := a.(app.Forking)
	has(forking, capFork)
	_, forkPoints := a.(app.ForkChecker)
	has(forking && forkPoints, capForkPoints)
	_, namer := a.(app.TerminalNamer)
	has(namer, capTerminalTitle)
	_, terminalStream := a.(app.TerminalStreamer)
	has(terminalStream, capTerminalStream)
	if t, ok := a.(app.TerminalAgent); ok {
		out.TerminalProgram = t.TerminalProgram()
		out.TerminalPromptFlag = t.TerminalPromptFlag()
		out.TerminalResumeFlag = t.TerminalResumeFlag()
	}
	if r, ok := a.(app.Resumable); ok {
		out.Resume = r.Resume()
	}
	if i, ok := a.(app.Interleaving); ok {
		out.InlineFiles = i.Interleaves()
	}
	if p, ok := a.(app.Provided); ok {
		out.ProviderDialects, out.ClaudeAccount = p.ProviderDialects(), p.ClaudeAccount()
	}
	if aa, ok := a.(app.AgentAccounts); ok && aa.AgentAccounts() {
		has(true, capAgentAccounts)
		out.AgentAccounts = true
	}
	if asw, ok := a.(app.AccountSwitcher); ok && asw.AgentAccounts() && asw.AccountSwitchSupported() {
		has(true, capAgentAccountSwitch)
		out.AgentAccountSwitch = true
	}
	return out
}

// output is a turn's app.Output, told to the Node.
type output struct {
	c           *conn
	out         string
	submitted   atomic.Bool
	effortReset atomic.Bool
}

func (o *output) Live(l app.Live) error {
	return o.c.call(context.Background(), "output/live", &apppb.PluginLive{Out: o.out, Item: l.Item, Replaces: l.Replaces}, nil)
}

func (o *output) Ask(ctx context.Context, r *apppb.Request) (app.Answer, error) {
	var got apppb.PluginAnswer
	if err := o.c.call(ctx, "output/ask", &apppb.PluginAsk{Out: o.out, Request: r}, &got); err != nil {
		return app.Answer{}, err
	}
	return app.Answer{Option: got.GetOption(), Message: got.GetMessage(), Answers: got.GetAnswers()}, nil
}

func (o *output) BindTurn(native string) error {
	return o.c.call(context.Background(), "output/bind-turn", &apppb.PluginBind{Out: o.out, Native: native}, nil)
}

func (o *output) Receipt(id string) error {
	return o.c.call(context.Background(), "output/receipt", &apppb.PluginReceipt{Out: o.out, Receipt: id}, nil)
}

func (o *output) Bind(native string) error {
	return o.c.call(context.Background(), "output/bind", &apppb.PluginBind{Out: o.out, Native: native}, nil)
}

func (o *output) BindHandoff(native string) error {
	return o.c.call(context.Background(), "output/bind", &apppb.PluginBind{Out: o.out, Native: native, PreserveHistory: true}, nil)
}

func (o *output) RollbackHandoff(previous string) error {
	return o.c.call(context.Background(), "output/bind", &apppb.PluginBind{Out: o.out, Native: previous, Rollback: true}, nil)
}

// Once submitted, even a typed denial cannot certify non-execution.
func (o *output) Submitted() { o.submitted.Store(true) }

func (o *output) EffortReset() { o.effortReset.Store(true) }

func (o *output) Applied() error {
	return o.c.call(context.Background(), "output/applied", &apppb.PluginOut{Out: o.out}, nil)
}

func (o *output) Alive() { o.c.notify("output/alive", &apppb.PluginOut{Out: o.out}) }

func (o *output) Moved(level string) error {
	return o.c.call(context.Background(), "output/moved", &apppb.PluginMoved{Out: o.out, Level: level}, nil)
}

func (o *output) Commands(list []*apppb.Command) error {
	return o.c.call(context.Background(), "output/commands", &apppb.PluginOutCommands{Out: o.out, Commands: list}, nil)
}

func (o *output) Account(account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions) error {
	return o.c.call(context.Background(), "output/account", &apppb.PluginOutAccount{Out: o.out, Account: account, Restrictions: restrictions}, nil)
}

func (o *output) Limits(windows []*apppb.LimitWindow) error {
	return o.c.call(context.Background(), "output/limits", &apppb.PluginLimits{Out: o.out, Windows: windows}, nil)
}

func (o *output) Call(ctx context.Context, tool string, args json.RawMessage) (string, error) {
	var got apppb.PluginCallResult
	err := o.c.call(ctx, "output/call", &apppb.PluginCall{Out: o.out, Call: app.CallOf(ctx), Tool: tool, Args: string(args)}, &got)
	return got.GetText(), err
}
