// Package app runs agent sessions on a Node: sessions are entities, their
// transcripts are logs projected from the agent's own files, and clients
// drive them with commands.
package app

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"github.com/openvandra/vandra/internal/router"
	"golang.org/x/time/rate"
	"google.golang.org/protobuf/proto"
)

const (
	agents           = "agents"
	sessions         = "sessions"
	history          = "history"
	natives          = "natives"
	requests         = "requests"
	usage            = "usage"
	usageHours       = "usage-hours"
	limits           = "limits"
	commands         = "agent-commands"
	devicesName      = "devices"
	pairings         = "pairings"
	httpsName        = "https"
	lanName          = "lan"
	connectionsName  = "connections"
	missingAgents    = "missing-agents"
	transcriptPrefix = "transcript/"
)

// Volatile lists the prefixes of collections holding runtime state, which
// agents rebuild after a restart and need not be stored durably.
var Volatile = []string{consensusName, loadingName, processesName, resourcesName, requests, agents, history, usage, usageHours, commands, devicesName, pairings, connectionsName, httpsName, lanName, passwordName, admissionName, missingAgents, browserName, browserTabsName, routersName, updateName, agentCatalog, agentInstallations, exitParticipation, exitGrants, voiceReachName}

func transcript(session string) string { return transcriptPrefix + session }

// SessionRef identifies a session to its agent.
type SessionRef struct {
	ID  string
	Cwd string
	// Native is what the agent last passed to Output.Bind for the session,
	// or the agent's session it continues.
	Native string
	// PriorNatives are read-only native session segments from earlier provider
	// handoffs, oldest first (at most maxCopied), used locally to preserve
	// displayed transcript history without sharing it with a new provider.
	PriorNatives []PriorNative
	// ForkFrom is the agent's session this one is a copy of. A turn that
	// finds no copy yet makes one, and binds it if Native is empty.
	ForkFrom string
	// ForkAt is the id of the item of ForkFrom's transcript the copy keeps
	// through; empty keeps it all.
	ForkAt string
	// Rewinds counts how often the session was taken back: an agent that
	// names a new session after ID names the one it starts then anew.
	Rewinds uint32
	// Permission is the id of the level the session is to run at; empty
	// means the agent's default.
	Permission string
	// Model and Effort are the ids of the model and effort the session's
	// turn is to use; empty means the agent's default.
	Model, Effort string
	// CustomModel was typed outside the catalog. ResetEffort distinguishes
	// clearing an explicit level from continuing with an unchanged default.
	CustomModel, ResetEffort bool
	// ClaudeAutoMemory is empty to inherit, or "on" or "off".
	ClaudeAutoMemory string
	IdleCompact      bool
	// Effective launch threshold. Older Nodes send only IdleCompact.
	IdleCompactThreshold int64
	// Provider is where the turn's model is to run; nil means where the
	// agent's own configuration says. Set for turns only.
	Provider *Provider
	// Turn names the turn being run, unique among the Node's turns, for the
	// agent to know it by when following it again. Set for turns only.
	Turn string
	// NativeTurn is the agent turn id bound before reattachment.
	NativeTurn string
	// Receipt is the execution receipt the turn was acknowledged with,
	// set only when the turn is followed again.
	Receipt string
	// Tools are what the Node offers the model, called through
	// Output.Call. Set for turns only.
	Tools []Tool
	// SkillDirs are optional Node-managed directories containing skill
	// bundles to attach to the session (e.g. via Claude Code's --add-dir).
	SkillDirs []string
}

// maxCopied bounds the parts a transcript copies from other files.
const maxCopied = 16

// commandDeadline bounds a device's command from its admission: one still
// waiting for the State then never runs and is answered timeout, so a
// message the sender was told failed does not go in late.
var commandDeadline = 30 * time.Second

// Transcript is where a session's transcript is: fixed stretches of other
// files, then the file the agent appends to. A fork may keep the history it
// copies in the original's file rather than its own.
type Transcript struct {
	Copied []Part
	Path   string
	// Unavailable means lookup failed. A successful lookup may have no path.
	Unavailable bool
}

// Part is the first Size bytes of a file, ending after a newline.
type Part struct {
	Path string
	Size int64
}

// PriorNative is a native session from an earlier provider handoff, cut at
// its last complete line when the handoff occurred.
type PriorNative struct {
	Native string
	Size   int64
}

// Past is a session in an agent's own history.
type Past struct {
	Native  string
	Cwd     string
	Title   string
	Updated time.Time
	// Branch is the git branch the agent recorded the session on, if any.
	Branch string
}

// Live is an item still being written, whole. Replaces names an earlier live
// item this one supersedes, as when an agent gives an item its transcript id
// only once it is finished. With no Item, Replaces is no longer live, as a
// retry once over, and is dropped.
type Live struct {
	Item     *apppb.Item
	Replaces string
}

// Answer is a user's choice for a request: an option for a Permission,
// answers for Questions, none if the user declined them.
type Answer struct {
	Option  string
	Message string
	Answers []*apppb.QuestionAnswer
	// Start and Remember answer a StartRequest.
	Start    *apppb.StartChoice
	Remember bool
}

// Output receives what an agent produces during a turn.
type Output interface {
	// Submitted marks the boundary before a prompt may be handed to the agent.
	// It is called before writing, including when an acknowledgement may be lost.
	Submitted()
	// Live reports an item still being written. Calls come from one
	// goroutine.
	Live(Live) error
	// Ask publishes a request for the user and waits for the answer, until
	// ctx or the turn ends. It may be called concurrently. An Id the agent
	// gives r names the request in the agent's own terms: asked again
	// under it, as after the Node restarts, it is the same request.
	Ask(ctx context.Context, r *apppb.Request) (Answer, error)
	// Bind records the agent's own id for the session durably, before the
	// agent acts on it, and hands it back in later SessionRefs.
	Bind(native string) error
	// Applied reports that the level the turn was started at is in force,
	// as the agent has confirmed it.
	Applied() error
	// Alive reports a sign of life from the agent, shown or not, such as
	// anything it sends about the turn. A turn that shows none for a long
	// time, while no request waits for the user, is stopped. It must be
	// cheap and may be called concurrently.
	Alive()
	// Moved reports that the agent changed level by itself, as when the
	// user approves a plan; the session runs at that level from then on.
	Moved(level string) error
	// Commands reports the commands the agent offers in the session, each
	// time it learns them; they replace those reported before.
	Commands(list []*apppb.Command) error
	// Account reports how the agent's own configuration signs in, as
	// learned when starting the session, and the uses that permits, as
	// Accounted answers them; account nil clears an earlier report. It
	// fails when those uses do not include how the turn was asked for:
	// the agent then ends the turn before sending its prompt.
	Account(account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions) error
	// Limits merges observed plan windows; absent windows retain their last
	// observation. A window the agent saw but could not read is sent as
	// UnreadLimitWindow; an event without windows is sent with none.
	Limits(windows []*apppb.LimitWindow) error
	// Call runs one of the turn's Tools with args, a JSON object, and
	// returns what the model is to read; an error's text is for the model
	// too, as the tool's failure. It may block long, as while waiting for
	// another session, and may be called concurrently. Cancelling ctx, or
	// the turn ending, ends it.
	Call(ctx context.Context, tool string, args json.RawMessage) (string, error)
}

// Agent runs turns of a coding agent that keeps each session's transcript in
// a file of lines.
type Agent interface {
	// Turn runs one turn of s on prompt and returns when the agent has
	// finished. Finished items go to the transcript. Cancelling ctx
	// interrupts the turn.
	Turn(ctx context.Context, s SessionRef, prompt Prompt, out Output) error
	// Transcript names the files holding s's transcript. They may not
	// exist yet.
	Transcript(s SessionRef) Transcript
	// Project turns one line of a transcript into items, which must keep
	// their ids when projected again.
	Project(line []byte) ([]*apppb.Item, error)
	// History lists up to limit sessions in the agent's own history, newest
	// first, including those started without Vandra.
	History(ctx context.Context, limit int) ([]Past, error)
	// Permissions lists the levels sessions can run at; the first is the
	// default. A turn runs at its SessionRef's level or fails.
	Permissions() []*apppb.PermissionLevel
}

// Shared is an Agent whose sessions processes outside this Node may run
// too, as one started in a terminal.
type Shared interface {
	// Elsewhere lists the sessions such processes run now.
	Elsewhere(ctx context.Context) ([]Outside, error)
	// TakeOver ends the process outside this Node running session native,
	// as its user would, and returns once it has ended. It fails where
	// none runs it.
	TakeOver(ctx context.Context, native string) error
}

// Tasking is an Agent whose sessions leave tasks running in the
// background, which end with the process that runs them.
type Tasking interface {
	// Live lists the sessions some process runs now, on this Node or
	// outside it, by native id, and since when: zero where not known.
	Live(ctx context.Context) (map[string]time.Time, error)
}

// Outside is a session a process outside this Node runs.
type Outside struct {
	Native string
	// Busy is set while it works on a turn; Terminal where it was started
	// from a terminal.
	Busy, Terminal bool
}

// Metered is an Agent whose records say what its models used.
type Metered interface {
	// Ledger lists every file the agent records usage in, including those
	// of sessions started without Vandra.
	Ledger(ctx context.Context) ([]LedgerFile, error)
	// Meter starts reading one such file.
	Meter() Meter
}

// Linewise is a Metered agent whose meter reads each line on its own:
// what a line's requests used depends on no other line, so lines may be
// metered apart, in any order, each by a new meter, whose State stays
// empty.
type Linewise interface {
	Metered
	MetersLinewise()
}

// Titled is an Agent that records in its transcript the titles of its
// sessions: those it gives, or a person gives them there.
type Titled interface {
	// LineTitle is the title line names its session with, "" if none.
	LineTitle(line []byte) string
}

// LedgerFile is a file of an agent's records: those of session Native's
// own conversation if Main, else of one of its subagents.
type LedgerFile struct {
	Path   string
	Native string
	Main   bool
}

// Meter reads the usage in one file's lines, given in order from its start.
type Meter interface {
	Line(line []byte) []Usage
	// State is what the meter has learned from the lines so far, such as
	// the model they run on, for a meter of the same agent to Resume
	// from, as after the Node restarts.
	State() []byte
	Resume(state []byte) error
}

// Batching is an Agent that reads many lines of its files in one call far
// faster than a line at a time, as one run as a plugin does: it reads them
// from the file itself, so they never cross to its process, and each call
// crosses there and back once.
type Batching interface {
	// ReadLines reads the first lines of r, as ReadRange does: with
	// project, the items of each, as Project gives them, none for a line it
	// cannot project; with m, one of this agent's Meters, what each line's
	// requests used, as m.Line says. It reads at least one line where r
	// holds a whole one.
	ReadLines(r LineRange, project bool, m Meter) ([]LineRead, error)
	// StreamLines reads all the whole lines of r, as ReadLines would one
	// call after another, giving each to each a few at a time in order,
	// while it reads on ahead, within bounds. An error each returns, or
	// ctx's end, stops it.
	StreamLines(ctx context.Context, r LineRange, project bool, m Meter, each func([]LineRead) error) error
}

// LineRange is the whole lines of the file at Path from byte From up to
// byte To; at most Lines of them, if Lines is not 0. Projected by a
// plugin, their items' images come described, without their bytes, unless
// Images asks for them.
type LineRange struct {
	Path     string
	From, To int64
	Lines    int
	Images   bool
}

// LineRead is a line read: the bytes it took, newline included, its items,
// what its requests used and, for a Titled agent, the title it names its
// session with, if projected.
type LineRead struct {
	Size  int64
	Items []*apppb.Item
	Used  []Usage
	Title string
}

// Usage is what one request to a model used.
type Usage struct {
	// ID names the request: one seen again, as in a fork's copy of its
	// original, counts once. Requests without an id always count.
	ID string
	At time.Time
	// Provider and Model name the model, as the prices know it.
	Provider, Model string
	// Through is the id of the Vandra provider the request went through,
	// where the agent's record names it.
	Through string
	Cwd     string
	Tokens  Tokens
	// Unpriced marks a request billed in a way the prices do not cover,
	// such as at a faster speed.
	Unpriced bool
	// Subagent marks a request a subagent made within the file.
	Subagent bool
	// Window is the most tokens the model's context held, as the agent
	// says; 0 leaves it to the prices.
	Window int64
	// Context is what the model's context held, where the agent says so
	// apart from Tokens, as one whose Tokens sum a turn's requests; 0 is
	// Tokens' prompt, and below 0 unknown.
	Context int64
	// Compacted marks no request but the session's context replaced by a
	// summary at At: how full it is is unknown until the next request.
	Compacted bool
	Boundary  *apppb.CompactBoundary
}

// Tokens are what one request used: the prompt read uncached, read from
// the cache, and written to it for five minutes or for an hour, and the
// output.
type Tokens struct {
	Input, CacheRead, CacheWrite, CacheWriteHour int64
	// CacheWriteUnstated is written to the cache for a lifetime the
	// record does not say: priced only where the model has one.
	CacheWriteUnstated int64
	Output             int64
}

// Offered is an agent a Node runs sessions with, under a stable id.
type Offered struct {
	searchPath []string
	ID         string
	Name       string
	Agent      Agent
}

// Missing is an agent the Node knows how to run but did not find installed.
type Missing struct {
	ID   string
	Name string
}

type App struct {
	ProcessText     TextProcessor
	translationWork translationWork
	replySlots      chan struct{}
	localChannels   map[string]state.ChannelHandler
	SessionLimits   SessionLimits
	// Consensus is the directory of this Node's consensus log, set before
	// Run; empty runs no consensus group.
	Consensus string
	// Witness runs the Node for its consensus group only: it hosts no
	// sessions.
	Witness bool
	group   appGroup
	slots   sessionSlots
	// queueLimit and outboxLimit, if set, take the place of what the
	// host's memory allows.
	queueLimit      queueRoom
	outboxLimit     int
	watchLimit      int
	nativeMu        sync.Mutex
	handoffMu       sync.Mutex
	handoffReserves map[string]string
	// Routers are configured by the owning Node before Run.
	Routers map[string]router.Router
	// inproc are the shipped routers, run here as plugin instances.
	inproc                    map[string]router.Router
	routerChanged, routerPull chan struct{}
	skillsChanged, skillsPull chan struct{}
	skillsReconcile           chan struct{}
	skillSettingsChanged      chan struct{}
	skillSettingsPull         chan struct{}
	skillsMatMu               sync.Mutex
	skillBundles              map[string]string
	gitCloneSkillRepo         func(ctx context.Context, cloneURL, ref, dest string) (string, error)
	skillRegistryURL          string
	terminals                 terminals
	followers                 shareFollowers
	liveFollowers             shareFollowers
	followWaits               followWaits
	// Missing are the agents to report as not installed, set before Run.
	Missing []Missing
	// ShareTokens and ShareNetwork are supplied by the owning Node before serving.
	ShareTokens      ShareTokens
	VerifyShareToken func([]byte, keywire.NetworkID, time.Time) (keywire.Token, error)
	ShareNetwork     ShareNetwork
	guestNotice      time.Duration
	shareAccept      chan struct{}
	exitDiscovery    exitDiscovery
	// engineWindows are the windows of the models this Node's agents
	// answered bridges with, as they reported them.
	engineWindows exit.Windows
	// exitAnswers are the answers this Node's agents give through bridges,
	// kept as a requester's link drops.
	exitAnswers  exit.Answers
	sealMu       sync.Mutex
	exitMu       sync.Mutex
	exitToggleMu sync.Mutex
	exitOff      atomic.Bool
	// exitSyncFailing says the last sync of the hosted Exit's providers
	// failed, so that a run of failures is logged once, and its end.
	exitSyncFailing atomic.Bool
	// exitHideErrors is the lender's choice that its Exit tell borrowers
	// a failure only in its own words.
	exitHideErrors  atomic.Bool
	exitFixed       bool
	exitCalls       map[*exitCall]struct{}
	exitPool        exitPool
	afterExitRedeem func() error
	ExitHost        ExitHost

	routerMu        sync.RWMutex
	routerPreparing atomic.Int32
	srv             *state.State
	// CommandResult reads the same durable outcomes used for command replay.
	CommandResult func(context.Context, state.CommandKey) (state.Outcome, []byte, bool, error)
	// gens holds the agents registered now, each as its current
	// generation; runCtx is Run's, set while it runs, under mu.
	gens *generations
	// plans are the agents whose plan is being read now.
	plans        planReads
	accountPlans serialGate
	runCtx       context.Context
	// accountsPoke wakes the serialized account-probe loop to drain the
	// coalesced per-agent pending set. accountProbesAhead names the agents
	// whose queued probe is asked before the others, in order.
	accountsMu           sync.Mutex
	accountProbesPending map[string]chan struct{}
	accountProbesAhead   []string
	accountsPoke         chan struct{}
	// gated holds sessions waiting on an agent or the memory gate,
	// under mu.
	gated       map[string]map[string]struct{}
	replacing   map[string]bool
	transcripts *transcripts
	uiStreams   uiStreams
	liveLogs    *liveLogs
	findCache   findCache
	imageFit    *imageFit
	// uploadUse is what of the uploads is in use.
	uploadUse storeUse
	// prep hashes the files shown by reference clients ask for.
	prep                    preparer
	follower                *follower
	tokenCalls              *tokenCalls
	localLists, mergedLists sessionCursors
	tokenSync               tokenSync
	badTokens               *badTokens
	// apiBodies bounds the request bodies the API holds at once.
	apiBodies bodyBudget
	// ManageAgents, set before Register, has the App manage the agents it
	// runs.
	ManageAgents *AgentManagement
	// manager carries out the agent management commands; nil refuses them.
	// mgr is the App's own, set while it manages its agents.
	manager agentManager
	mgr     *manager

	mu        sync.Mutex
	dirty     map[string]struct{} // sessions to look at
	active    map[string]*turn
	stepping  bool
	turnPause chan struct{}
	// updateReserved says the Node's own update holds its reservation:
	// no agent is installed or updated until it is released.
	updateReserved bool
	// children are this Node's sessions by the session that started them.
	children childIndex
	// recent is which providers sessions chose, for what stands in for an
	// own configuration that cannot run.
	recent recentProviders
	// toolSchemas and toolFuncs are the tools turns offer, by method and
	// by tool name; set before Start.
	toolSchemas map[string]json.RawMessage
	toolFuncs   map[string]askingFunc
	// waiters are tool calls waiting for replies; guarded by mu.
	waiters map[*waiter]struct{}
	// outbox holds the messages still to be delivered, with when each
	// was made, and delivering those being tried; guarded by mu.
	outbox     map[string]int64
	delivering map[string]struct{}
	outboxPoke chan struct{}
	// providersChanged says this Node's shared providers changed, to tell
	// the other Nodes; providersPull, that another Node's did.
	providersChanged, providersPull chan struct{}
	providerCleanup                 chan struct{}
	accountCleanups                 chan struct{}
	accountOps                      map[string]*accountOpState
	onBeforeActiveTurn              func(sessionID string)
	// childDefaultsChanged says this Node's setting of what started
	// sessions run changed; childDefaultsPull, that another Node's did.
	childDefaultsChanged, childDefaultsPull chan struct{}
	antigravityChanged, antigravityPull     chan struct{}
	antigravityACP                          atomic.Bool
	// retracks counts, by session, the times its turn was followed again
	// after losing track of its agent; guarded by mu.
	retracks map[string]int
	// retries holds when each session's failed turn is to be resumed, and
	// retryPoke says it changed; guarded by mu.
	retries     map[string]time.Time
	retryPoke   chan struct{}
	watchPoke   chan struct{}
	prompts     promptClock
	watchFirst  sync.Map // watch id to buffered first output channel
	retryDelays []time.Duration
	// limitSlack is how long after a plan limit resets a turn stopped at
	// it resumes.
	limitSlack time.Duration
	// childSweep is where the quiet-child sweep goes on from.
	childSweep childSweep
	// providersListed says an endpoint is to have its models listed.
	providersListed chan struct{}
	// keysChanged says a provider's key was written anew, and the one it
	// replaces is to be removed.
	keysChanged chan struct{}
	// relaysMu orders the changes to the Network's relay list;
	// relaysChanged and relaysPull are as for providers.
	relaysMu                  sync.Mutex
	relaysChanged, relaysPull chan struct{}
	// workersDev is whether this Node's resolver misdirects workers.dev.
	workersDev workersDevCheck
	// Cloudflare deploys the relay Worker, keeping its token in
	// CloudflareFile; without both this Node deploys none. Set them before
	// the Node serves.
	Cloudflare     Cloudflare
	CloudflareFile string
	cf             cloudflareRun
	// cloudflareChanged and cloudflarePull are as for providers, for the
	// Network's Cloudflare token.
	cloudflareChanged, cloudflarePull chan struct{}
	// VoiceFile holds the Network's dictation setting and secrets.
	// Set it before the Node serves; empty disables voice settings.
	VoiceFile string
	voice     voiceRun
	// Build is when this Node's build was committed, in unix seconds; 0 if
	// the build does not say. The newest build does the Network's chores.
	// Set it before Run.
	Build   int64
	Version string
	// pendingAsks are, by session, the asks not yet settled, and sends
	// the pace each session sends at lately; guarded by mu.
	pendingAsks map[string]map[string]struct{}
	sends       map[string]*rate.Limiter
	wake        chan struct{}
	turns       workGroup
	// stall is how long a turn may stay silent; see watch.
	stall              time.Duration
	workWait, workPoll time.Duration
	// earlierSince is, by session, since when its queue waits for earlier
	// work; guarded by mu, at most a session each.
	earlierSince map[string]time.Time
	// earlierUnanswered is, by session, since when its agent has not said
	// whether earlier work holds its waiting queue; guarded by mu.
	earlierUnanswered map[string]time.Time
	// StateDir is the Node's own state directory, holding identity keys and
	// private state; file reads refuse paths inside it other than Scratch
	// and Worktrees. Set it before the Node serves.
	StateDir             string
	privatePathsWarnMu   sync.Mutex
	privatePathsLastWarn string
	privatePathsNoted    map[string]bool
	privateLinks         linkIndexer
	// Scratch holds the directories of sessions in no project, one each;
	// without it there are none. Set it before the Node serves.
	Scratch string
	// DataDir is the Node storage volume to measure.
	DataDir string
	// Worktrees holds linked worktrees; without it the Node cannot add
	// them. Set it before the Node serves.
	Worktrees string
	// Secrets holds the providers' keys and tokens, one file each; without
	// it there are no providers. Set it before the Node serves.
	Secrets       string
	secretFilesMu sync.Mutex
	// BridgesAddr is the file keeping the loopback address agents reach
	// bridges at; without it this Node's agents use none. Set it before Run.
	BridgesAddr string
	bridges     atomic.Pointer[bridgeServer]
	// bridging keeps one bridge per agent and provider bridged to.
	bridging sync.Mutex
	// bridgeUsers are, by session id, the engines its agent used through
	// bridges; guarded by mu.
	bridgeUsers map[string]*bridgeUse
	// bridgeWindows are, by bridge and model, the context window its
	// engine said the model has.
	bridgeWindows map[string]int64
	// Uploads holds the files clients send with messages; without it they
	// send none. Set it before the Node serves.
	Uploads string
	// Favicons keeps the icons of the sites conversations link to; without
	// it the Node serves none. Set it before the Node serves.
	Favicons string
	// Browser holds the browser pages beside conversations open in: its
	// profile, and one fetched for a machine with none; without it there
	// is no browser. Set it before the Node serves.
	Browser string
	// Holder runs a process holder, and BrowserPipe a browser on its stdin
	// and stdout, as the vandra command does with arguments; with both,
	// the browser and its pages carry on while the Node restarts. Set
	// them before the Node serves.
	Holder, BrowserPipe []string
	// TerminalHolds keeps the private sockets for native agent terminals.
	TerminalHolds     string
	terminalViewers   sync.Map
	terminalLifecycle sync.Mutex
	terminalTitles    sync.Map
	browse            *browsing
	// SearchIndex keeps what was said in sessions; without it there is no
	// search. Set it before the Node serves.
	SearchIndex SearchIndex
	// TranscriptIndex keeps where the items of transcripts are across
	// restarts; without it a transcript is read whole when first opened.
	// Set it before the Node serves.
	TranscriptIndex TranscriptIndex
	// Home is the user's home directory, which sessions there are marked
	// as being in; empty marks none.
	Home string
	// Devices are the devices paired with the Node; without them clients
	// cannot see or manage any. Set it before the Node serves.
	Devices Devices
	// HTTPS is how the Node serves other devices over HTTPS; without it
	// clients cannot change it. Set it before the Node serves.
	HTTPS  HTTPS
	Relays Relays
	// Network names the Network through this Node's owner signer.
	Network Network
	// RenameNode changes this Node's own name in the roster.
	RenameNode func(string) error
	// LAN is whether the Node serves devices on its local network; without
	// it clients cannot change it. Set it before the Node serves.
	LAN LAN
	// Updates finds and installs releases of the Node; without it clients
	// cannot update it. Set it before the Node serves.
	Updates Updates
	// Password is the Node's password; without it clients cannot set one.
	// Set it before the Node serves.
	Password    Password
	Admission   Admission
	admissionMu sync.Mutex
	// Nodes are the other Nodes of the Network; without them the app cannot
	// reach them. Set it before the Node serves.
	Nodes Nodes
	// deviceListsMu serializes replacement of the published device lists.
	deviceListsMu  sync.Mutex
	devicesListed  map[string]struct{}
	pairingsListed map[string]struct{}
	// presentNodes is the latest owner NodeID set passed to PruneRemovedNodes
	// (under mu), used by outboxLoop to fail persisted messages on startup.
	presentNodes map[keywire.NodeID]struct{}
	// sessionKeysMu serializes bridge session-key creation with post-prune
	// session-key cleanup so a recreated bridge never loses its new key.
	sessionKeysMu sync.Mutex
	// Test hooks for PruneRemovedNodes race and rollback coverage.
	beforePruneDelete       func()
	afterFirstPruneDelete   func() error
	beforeSessionKeyCleanup func()
	// connectionsMu serializes replacement of the published connections.
	connectionsMu     sync.Mutex
	connectionsListed map[string]struct{}
	// Pending device intents are guarded by mu and bounded by the mirrored
	// collections: at most 256 device keys and 16 pairing ids.
	pendingRevokes map[string]*apppb.EventActor
	pendingAnswers map[string]pairingAnswer
	pendingKeeps   map[string]struct{}
	pendingRenames map[string]deviceRename
	// Active device intents carry the acting device into synchronous
	// SetDevices / SetPairings updates from devicesLoop.
	activeRevokes map[string]*apppb.EventActor
	activeAnswers map[string]pairingAnswer
	activeRenames map[string]*apppb.EventActor
	devicesWake   chan struct{}

	// ledgerPoke asks the ledger loop to read the agents' records again.
	ledgerPoke chan struct{}
	// prices are those spending is estimated with.
	prices atomic.Pointer[prices.Prices]
	// priceBook is how each provider is priced, as the ledger last read.
	priceBook atomic.Pointer[priceBook]
	// LedgerCache is where the ledger keeps how far it has read the
	// agents' records, so that starting again it reads only what they
	// gained; without it every record is read on starting.
	LedgerCache string
	// ListModels has the Node ask its endpoints for the models they list,
	// every while; set before Run.
	ListModels bool
	// PriceCache holds what the price sources last sent; without it the
	// Node reads no prices from the web and uses the catalog alone. Set it
	// before the Node serves.
	PriceCache string
	// priceURL is where a source publishes its prices.
	priceURL func(prices.Source) string
	// pricesPoke asks the prices loop to read the source chosen.
	pricesPoke chan struct{}
	// searchPoke asks the index loop to read the agents' files again.
	searchPoke chan struct{}
	// scanPoke asks the turn scan loop to look again now.
	scanPoke chan struct{}
	// ownProjects are the worktrees added as projects of their own.
	ownProjects atomic.Pointer[map[string]struct{}]
	// indexed is set once the index loop has read everything once.
	indexed atomic.Bool
	// refresh asks Run to read the agents' history again.
	refresh chan struct{}
	// rebuilding holds one rebuild of a removed directory at a time.
	rebuilding sync.Mutex
	// takeOvers are the sessions to take over from processes outside this
	// Node, for the elsewhere loop.
	takeOvers     chan takeOverAsk
	elsewherePoke chan struct{}
	// stopAsks are what sessions' processes are asked to do, and stopping
	// what is being done of it; guarded by mu.
	stopAsks        map[string]stopAsk
	stopping        map[string]stopAsk
	archiving       map[string]bool
	switching       map[string]bool
	switchedAccount map[string]bool
	// processesPoke asks the processes loop to measure them again now.
	processesPoke chan struct{}
	// backgroundPoke asks the background loop to look again now.
	backgroundPoke  chan struct{}
	backgroundCheck chan chan error
	// loadPoke asks the loading loop to look again.
	loadPoke chan struct{}
	// taskReads are sessions whose transcripts to read, for whether they
	// have background tasks running to be known.
	taskReads chan string
	// tasked are the sessions shown with background tasks running, as the
	// background loop last left them.
	tasked atomic.Pointer[map[string]struct{}]
	// outlived are the sessions whose process runs none of the tasks their
	// transcript, as read then, has running: an earlier one began them.
	outlived atomic.Pointer[map[string]taskSnapshot]
	// outside is what the elsewhere loop last found running outside this
	// Node, by past id, for the history loop to keep on its entries.
	outside atomic.Pointer[map[string]*apppb.Elsewhere]
	// listed holds the "history" ids published per agent; only the history
	// loop touches it.
	listed map[string]map[string]struct{}
	// looking reads the directories history and usage are placed by.
	looking looker
	// models holds what each Modeled agent last said it offers; guarded by
	// mu.
	models map[string][]*apppb.Model
	// ownProviders holds structured model associations for agents that
	// declare the own_providers capability; guarded by mu.
	ownProviders map[string][]*apppb.AgentOwnProvider
	// agentCommands holds what each Commanded agent last offered; guarded
	// by mu.
	agentCommands map[string][]*apppb.Command
	// sessionAccounts keeps a slower startup probe from replacing a
	// session's report. Only touched inside store transactions.
	sessionAccounts map[string]uint64
	// plugins are the Network's plugins as this Node knows them, once Run
	// has loaded them.
	plugins atomic.Pointer[plugins]
	// offers are what the Nodes lately said they offer, for routers.
	offers offerCache
}

func New(offered ...Offered) *App {
	a := &App{
		replySlots: make(chan struct{}, 8),
		VerifyShareToken: func(b []byte, network keywire.NetworkID, now time.Time) (keywire.Token, error) {
			return keywire.VerifyToken(b, network, now, Domain)
		},
		guestNotice:          guestNotice,
		shareAccept:          make(chan struct{}, 8),
		gens:                 newGenerations(),
		accountsPoke:         make(chan struct{}, 1),
		accountProbesPending: map[string]chan struct{}{},
		gated:                map[string]map[string]struct{}{},
		replacing:            map[string]bool{},
		dirty:                map[string]struct{}{},
		wake:                 make(chan struct{}, 1),
		active:               map[string]*turn{},
		toolFuncs:            map[string]askingFunc{},
		toolSchemas:          map[string]json.RawMessage{},
		waiters:              map[*waiter]struct{}{},
		outbox:               map[string]int64{},
		delivering:           map[string]struct{}{},
		outboxPoke:           make(chan struct{}, 1),
		providersChanged:     make(chan struct{}, 1),
		providersPull:        make(chan struct{}, 1),
		providerCleanup:      make(chan struct{}, 1),
		accountCleanups:      make(chan struct{}, 1),
		accountOps:           map[string]*accountOpState{},
		routerChanged:        make(chan struct{}, 1),
		inproc:               inprocRouters(),
		routerPull:           make(chan struct{}, 1),
		skillsChanged:        make(chan struct{}, 1),
		skillsPull:           make(chan struct{}, 1),
		skillsReconcile:      make(chan struct{}, 1),
		skillSettingsChanged: make(chan struct{}, 1),
		skillSettingsPull:    make(chan struct{}, 1),
		childDefaultsChanged: make(chan struct{}, 1),
		childDefaultsPull:    make(chan struct{}, 1),
		antigravityChanged:   make(chan struct{}, 1),
		antigravityPull:      make(chan struct{}, 1),
		providersListed:      make(chan struct{}, 1),
		keysChanged:          make(chan struct{}, 1),
		retracks:             map[string]int{},
		retries:              map[string]time.Time{},
		retryPoke:            make(chan struct{}, 1),
		watchPoke:            make(chan struct{}, 1),
		prompts:              promptClock{poke: make(chan struct{}, 1)},
		retryDelays:          defaultRetryDelays,
		limitSlack:           defaultLimitSlack,
		relaysChanged:        make(chan struct{}, 1),
		relaysPull:           make(chan struct{}, 1),
		pendingAsks:          map[string]map[string]struct{}{},
		sends:                map[string]*rate.Limiter{},
		refresh:              make(chan struct{}, 1),
		takeOvers:            make(chan takeOverAsk, 16),
		elsewherePoke:        make(chan struct{}, 1),
		stopAsks:             map[string]stopAsk{},
		stopping:             map[string]stopAsk{},
		archiving:            map[string]bool{},
		switching:            map[string]bool{},
		switchedAccount:      map[string]bool{},
		processesPoke:        make(chan struct{}, 1),
		backgroundPoke:       make(chan struct{}, 1),
		backgroundCheck:      make(chan chan error),
		loadPoke:             make(chan struct{}, 1),
		taskReads:            make(chan string, 16),
		ledgerPoke:           make(chan struct{}, 1),
		searchPoke:           make(chan struct{}, 1),
		scanPoke:             make(chan struct{}, 1),
		listed:               map[string]map[string]struct{}{},
		models:               map[string][]*apppb.Model{},
		ownProviders:         map[string][]*apppb.AgentOwnProvider{},
		agentCommands:        map[string][]*apppb.Command{},
		sessionAccounts:      map[string]uint64{},
		stall:                stallAfter,
		pendingRevokes:       map[string]*apppb.EventActor{},
		pendingAnswers:       map[string]pairingAnswer{},
		pendingKeeps:         map[string]struct{}{},
		pendingRenames:       map[string]deviceRename{},
		activeRevokes:        map[string]*apppb.EventActor{},
		activeAnswers:        map[string]pairingAnswer{},
		activeRenames:        map[string]*apppb.EventActor{},
		devicesWake:          make(chan struct{}, 1),
	}
	a.refresh <- struct{}{}
	a.voice.changed = make(chan struct{}, 1)
	a.voice.pull = make(chan struct{}, 1)
	a.voice.reprobe = make(chan struct{}, 1)
	a.cf.jobs = make(chan cloudflareJob, 1)
	a.cf.poke = make(chan struct{}, 1)
	a.cloudflareChanged = make(chan struct{}, 1)
	a.cloudflarePull = make(chan struct{}, 1)
	a.prices.Store(prices.Embedded)
	a.priceURL = prices.Source.URL
	a.pricesPoke = make(chan struct{}, 1)
	a.prep.poke = make(chan struct{}, 1)
	a.prep.running = map[string]*prepareJob{}
	for _, o := range offered {
		a.gens.register(o, "")
	}
	a.offerMessaging()
	a.offerBrowser()
	a.offerShow()
	a.offerUI()
	a.offerAsking("request_secret", a.secretTool)
	a.offerAsking("session_watch", a.watchTool)
	a.offer("session_unwatch", a.unwatchTool)
	a.offer("session_watches", a.watchesTool)
	a.offer("request_link", a.linkTool)
	a.offer("request_status", a.statusTool)
	a.follower = newFollower()
	a.tokenCalls = newTokenCalls()
	a.tokenSync = newTokenSync()
	a.badTokens = newBadTokens()
	a.imageFit = newImageFit()
	a.transcripts = newTranscripts(a.lookup, a.prices.Load, a.follower)
	a.transcripts.book = a.priceBook.Load
	a.liveLogs = newLiveLogs()
	a.transcripts.cache = func() TranscriptIndex { return a.TranscriptIndex }
	a.transcripts.turns = a.readNodeTurns
	a.transcripts.tasksChanged = a.pokeBackground
	a.transcripts.loadStarted = a.pokeLoading
	a.transcripts.ready = a.pokeScan
	a.browse = newBrowsing(a)
	return a
}

// Register wires the App's handlers onto srv. It runs before srv's
// extension is made, while registrations are still open. It indexes
// existing sessions before admitting work.
func (a *App) Register(srv *state.State) error {
	a.srv = srv
	a.slots.memory = sessionMemory()
	a.slots.ids = make(map[string]bool)
	if err := a.indexSessions(context.Background()); err != nil {
		return err
	}
	if a.ManageAgents != nil && a.mgr == nil {
		a.mgr = a.ownManager(a.ManageAgents)
		a.manager = a.mgr
	}
	r := newCatalogued(srv)
	// Transcripts go compressed (about 3x smaller); see compressed for what
	// that accepts. The live log stays plain: its small, frequent deltas
	// compress poorly and would give a party that injects text and sees
	// ciphertext lengths many observations.
	r.HandleLogs(transcriptPrefix, a.transcripts, state.Compressed())
	r.HandleLogs(liveLogPrefix, a.liveLogs)
	r.HandleBlobs(imagePrefix, imageBlobs{a})
	r.HandleBlobWrites(uploadPrefix, uploadSink{a})
	r.HandleBlobs(subagentPrefix, wholeBlobs{subagents{a}})
	r.HandleBlobs(faviconPrefix, wholeBlobs{newFavicons(func() string { return a.Favicons })})
	pf := newPathFiles()
	r.HandleBlobs(filePrefix, fileBlobs{a, pf})
	r.HandleQuery(catalogueQuery, catalogue{a})
	r.HandleQuery(listSessionsQuery, sessionLister{a})
	r.HandleQuery("session.watches", watchLister{a})
	r.HandleQuery(readSessionQuery, sessionReader{a})
	r.registerFollow(a)
	r.HandleQuery(transcriptFromQuery, transcriptFrom{a})
	r.HandleQuery(transcriptBackQuery, transcriptBack{a})
	r.HandleQuery(transcriptFindQuery, transcriptFind{a})
	r.HandleQuery(partyQuery, partyLookup{a})
	r.HandleUnlocked(deliverCommand, a.deliverHandler)
	r.HandleUnlocked(sendCommand, a.sendHandler)
	r.Handle(waitCommand, resultCommand(messageWaiter{a}.Query))
	r.HandleUnlocked(fileShowCommand, a.turnShowHandler)
	r.HandleQuery(actQuery, sessionActor{a, actQuery})
	r.HandleQuery(archiveActQuery, sessionActor{a, archiveActQuery})
	r.HandleQuery(sessionCapabilitiesQuery, sessionCapabilities{a})
	r.HandleChannel(bridgeChannel, a.serveRemoteBridge)
	r.HandleChannel(resumeChannel, a.resumeRemoteBridge)
	r.HandleQuery(searchQuery, searcher{a})
	r.HandleQuery(agentListQuery, agentLister{a})
	r.HandleQuery(agentOperationsQuery, operationLister{a})
	r.HandleQuery(processListQuery, processLister{a})
	r.HandleQuery(limitsListQuery, limitsLister{a})
	r.HandleQuery(requestListQuery, requestLister{a})
	r.HandleQuery(promptListQuery, promptLister{a})
	r.HandleQuery(filesQuery, filer{a})
	r.Handle(inviteQuery, resultCommand(inviter{a}.Query))
	r.Handle(handoffQuery, resultCommand(handoffOpener{a}.Query))
	r.Handle(httpsQuery, resultCommand(httpsSetter{a}.Query))
	r.HandleQuery("relay.list", relayQuery{a: a})
	r.Handle("relay.set", resultCommand(relayQuery{a: a, set: true}.Query))
	r.HandleUnlocked(connectCloudflareQuery, unlockedCommand(cloudflareConnector{a}.Query))
	r.HandleUnlocked(disconnectCloudflareQuery, unlockedCommand(cloudflareDisconnector{a}.Query))
	r.HandleUnlocked(cancelCloudflareQuery, unlockedCommand(cloudflareCanceller{a}.Query))
	r.HandleUnlocked("node.rename", unlockedCommand(a.renameNode))
	r.Handle("network.rename", resultCommand(networkRename{a}.Query))
	r.Handle(lanQuery, resultCommand(lanSetter{a}.Query))
	r.Handle(lanAPIQuery, resultCommand(lanAPISetter{a}.Query))
	r.HandleQuery(inspectUpdateQuery, ownerUpdate{a})
	r.HandleUnlocked(applyUpdateCommand, unlockedCommand(ownerUpdate{a}.apply), state.WithDeadline(apiCallLimit))
	r.HandleUnlocked(updateAllCommand, unlockedCommand(a.updateBatch), state.WithDeadline(apiCallLimit))
	r.HandleUnlocked(updateCheckQuery, unlockedCommand(updateChecker{a}.Query), state.WithDeadline(apiCallLimit))
	r.HandleUnlocked(updateInstallQuery, unlockedCommand(updateInstaller{a}.Query), state.WithDeadline(apiCallLimit))
	r.Handle(updateSetQuery, resultCommand(updateSetter{a}.Query))
	r.HandleUnlocked(browserOpenQuery, unlockedCommand(browserOpener{a.browse}.Query))
	r.HandleQuery(browserListQuery, browserLister{a.browse})
	r.HandleQuery(browserOutlineQuery, browserOutliner{a.browse})
	r.HandleUnlocked(browserActQuery, unlockedCommand(browserActor{a.browse}.Query))
	r.HandleQuery(browserScreenshotQuery, browserScreenshotter{a.browse})
	r.HandleUnlocked(browserEvaluateCommand, unlockedCommand(browserEvaluator{a.browse}.Query))
	r.HandleUnlocked(browserConsoleCommand, unlockedCommand(browserConsoler{a.browse}.Query))
	r.HandleUnlocked(browserMediaCommand, unlockedCommand(browserMediar{a.browse}.Query))
	r.HandleUnlocked(browserDownloadQuery, unlockedCommand(browserDownloader{a.browse}.Query))
	r.HandleUnlocked(browserSelectedQuery, unlockedCommand(browserSelection{a.browse}.Query))
	r.HandleQuery(browserClipboardQuery, browserClipboardReader{a.browse})
	r.HandleUnlocked(browserCheckQuery, unlockedCommand(browserChecker{a.browse}.Query))
	r.HandleQuery(browserFrameableQuery, browserFrameable{})
	r.HandleChannel(browserViewChannel, a.browse.viewBrowser)
	r.HandleChannel("terminal.view", a.viewTerminal)
	r.HandleChannel(commandOutputChannel, a.followCommand)
	r.HandleUnlocked("command.stop", unlockedCommand(a.stopCommand), state.WithDeadline(commandDeadline))
	r.Handle(passwordQuery, resultCommand(passwordSetter{a}.Query))
	r.HandleUnlocked("admission.configure", unlockedCommand(admissionSetter{a}.Query))
	r.HandleQuery(dirsQuery, dirLister{a})
	r.HandleQuery(fileReadQuery, fileReader{a, pf})
	r.HandleQuery(worktreesQuery, worktreeLister{a})
	r.HandleQuery(branchQuery, branchReader{a})
	r.HandleQuery(changesQuery, changeLister{a})
	r.HandleUnlocked(addWorktreeQuery, a.worktreeAddHandler)
	r.HandleQuery(enginesQuery, engineLister{a})
	r.Handle(openQuery, resultCommand(opener{a}.Query))
	r.HandleUnlocked(releaseQuery, unlockedCommand(releaser{a}.Query))
	r.HandleQuery(providerModelsQuery, providerModelLister{a})
	r.HandleQuery(providerCatalogQuery, providerCatalogLister{a})
	r.HandleQuery(providerResolveQuery, providerResolver{})
	r.HandleQuery("provider.cleanup", providerCleaner{a})
	r.HandleQuery(stampsQuery, providerStamper{a})
	r.HandleQuery(pullQuery, providerPuller{a})
	r.HandleQuery(changedQuery, providersTold{a})
	r.HandleQuery(skillListQuery, skillLister{a})
	r.HandleUnlocked(skillSaveCommand, unlockedCommand(skillSaver{a}.Query), state.WithDeadline(commandDeadline))
	r.HandleQuery(skillDiscoverQuery, skillDiscoverer{a})
	r.HandleUnlocked(skillAdoptCommand, unlockedCommand(skillAdopter{a}.Query), state.WithDeadline(commandDeadline))
	r.HandleUnlocked(skillImportGitCommand, unlockedCommand(skillGitImporter{a}.Query), state.WithDeadline(apiCallLimit))
	r.HandleUnlocked(skillSyncGitCommand, unlockedCommand(skillGitSyncer{a}.Query), state.WithDeadline(apiCallLimit))
	r.HandleQuery(skillSearchRegistryQuery, skillRegistrySearcher{a})
	r.HandleQuery(skillStampsQuery, skillStamper{a})
	r.HandleQuery(skillPullQuery, skillPuller{a})
	r.HandleQuery(skillChangedQuery, skillsTold{a})
	r.HandleQuery(skillSettingsGetQuery, skillSettingsGetter{a})
	r.HandleQuery(skillSettingsSharedQuery, skillSettingsSharer{a})
	r.HandleQuery(skillSettingsChangedQuery, skillSettingsTold{a})
	r.HandleQuery(projectListSkillOverridesQuery, projectSkillOverridesLister{a})
	r.HandleQuery(sharedRelaysQuery, relaysSharer{a})
	r.HandleQuery(relaysChangedQuery, relaysTold{a})
	r.HandleChannel(voiceDictateChannel, a.dictateVoice)
	r.HandleChannel("agent.signIn", a.signIn)
	r.HandleChannel("provider.signIn", a.providerSignIn)
	r.HandleLogs(operationLogPrefix, operationLogSource{a})
	r.HandleQuery(sharedVoiceQuery, voiceSharer{a})
	r.HandleQuery(tokenSelfQuery, tokenSelf{})
	r.HandleQuery(tokenStampsQuery, tokenStamper{a})
	r.HandleQuery(tokenPullQuery, tokenPuller{a})
	r.HandleQuery(tokenChangedQuery, tokensTold{a})
	r.HandleQuery(tokenForwardQuery, tokenForwarder{a, tokenForwardQuery})
	r.HandleUnlocked(tokenForwardCommand, unlockedCommand(tokenForwarder{a, tokenForwardCommand}.Query), state.WithDeadline(apiCallLimit))
	r.HandleUnlocked(tokenArchiveCommand, unlockedCommand(tokenForwarder{a, tokenArchiveCommand}.Query), state.WithDeadline(apiCallLimit))
	r.HandleQuery(voiceChangedQuery, voiceTold{a})
	r.HandleQuery(sharedAntigravityQuery, antigravitySharer{a})
	r.HandleQuery(antigravityChangedQuery, antigravityTold{a})
	r.HandleUnlocked("agent.discoverModels", unlockedCommand(modelDiscoverer{a}.Query))
	r.Handle("agent.refreshLimits", resultCommand(limitsReader{a}.Query))
	r.HandleQuery(sharedDefaultsQuery, defaultsSharer{a})
	r.HandleQuery(routerCheckQuery, pluginQuery(a.checkRouter))
	r.HandleQuery(sharedRouterQuery, routerSharer{a})
	r.HandleQuery(routerChangedQuery, routerTold{a})
	r.HandleQuery(defaultsChangedQuery, defaultsTold{a})
	r.HandleQuery(voiceReachQuery, voiceReachTeller{a})
	r.HandleQuery(sharedCloudflareQuery, cloudflareSharer{a})
	r.HandleQuery(cloudflareChangedQuery, cloudflareTold{a})
	r.HandleQuery(releaseNotesQuery, newReleaseNotesReader(a.Version))
	r.HandleQuery(buildQuery, buildTeller{a})
	r.HandleQuery(consensusRecvQuery, consensusReceiver{a})
	r.HandleBlobs(consensusBlobs, wholeBlobs{consensusSnapshots{a}})
	for _, name := range []string{"session.archive", "session.archiveLeaf", "session.archiveReviewed"} {
		r.HandleUnlocked(name, a.archiveCommand, state.WithDeadline(commandDeadline))
	}
	r.HandleUnlocked("session.update", a.updateCommandUnlocked, state.WithDeadline(commandDeadline))
	for name, h := range a.commands() {
		if guestAllowedCommand(name) {
			memberHandler := h
			cmdName := name
			h = func(ctx context.Context, c state.Call) error {
				if c.Peer.Role == keywire.RoleGuest {
					return a.guestCommand(cmdName)(ctx, c)
				}
				return memberHandler(ctx, c)
			}
		}
		r.Handle(name, acted(h), state.WithDeadline(commandDeadline))
	}
	a.registerExitGrants(r)
	r.HandleUnlocked("router.save", unlockedCommand(a.saveRouter))
	r.registerPlugins(a)
	a.registerSharing(r)
	a.localChannels = r.channels
	return r.done()
}

// compressed are the collections whose rows go compressed: the large ones.
// They, like the transcript logs, hold no credentials, tokens, keys,
// accounts or pairing data; never add one that does. Transcripts and
// titles may still hold secrets a user or agent wrote next to third-party
// text: compressing them accepts that a party who both injects content and
// sees ciphertext lengths learns something, as HTTPS with gzip does.
var compressed = []string{sessions, history, usage, usageHours, projects}

// Collections declares the Node's state collections as the catalogue
// does: durable internal collections, declared nowhere, stay private
// (NoPeers); the declared ones reach the callers declared, kept durably
// unless Volatile, and the share/ prefix is the guests' view, served by the
// App.
func (a *App) Collections() []state.Collection {
	cols := []state.Collection{{Name: "", Prefix: true, Mode: state.Owned, Storage: state.Persistent, Access: state.NoPeers}}
	for _, s := range api.Node.Surfaces() {
		if s.Kind != apppb.SurfaceKind_SURFACE_KIND_COLLECTION {
			continue
		}
		c := state.Collection{Name: s.Name, Prefix: s.Prefix, Mode: state.Owned, Storage: state.Persistent, Access: peers(s.Callers),
			Compress: slices.Contains(compressed, s.Name)}
		if slices.Contains(Volatile, s.Name) {
			c.Storage = state.Live
		}
		switch s.Name {
		case "share/":
			c.Storage, c.View = state.Live, a
		case admissionName:
			c.View = admissionView{a}
		}
		cols = append(cols, c)
	}
	return cols
}

// Run starts and cancels turns as sessions change, until ctx ends; then it
// interrupts running turns and waits for them. When ctx ends with
// ErrDetached, turns whose agents carry on are left to the next Node.
func (a *App) Run(ctx context.Context) error {
	defer func() {
		// An earlier user cancellation can mask ErrDetached on a turn.
		// Arm shutdown independently, including plugins still draining.
		for _, gen := range a.gens.running() {
			if p, ok := gen.Agent.(interface{ BeginShutdown() func() }); ok {
				defer p.BeginShutdown()()
			}
		}
		a.closeExitConns()
		a.terminals.shutdown()
		a.turns.closeAndWait()
		a.closeOwned(context.Cause(ctx))
		a.closeExitConns()
	}()
	if err := a.resetShareGuests(ctx); err != nil {
		return err
	}
	if err := a.pruneLimits(ctx); err != nil {
		return err
	}
	if a.Witness {
		a.inproc = nil
	}
	groupCtx, stopGroup := context.WithCancel(ctx)
	defer stopGroup()
	if err := a.startGroup(groupCtx); err != nil {
		return err
	}
	g := a.group.node.Load()
	if err := a.loadPlugins(ctx); err != nil {
		if g != nil {
			g.Stop()
		}
		return err
	}
	if g != nil {
		a.turns.Go(func() { a.groupLoop(groupCtx, g) })
	}
	if err := a.publishRouters(ctx); err != nil {
		return err
	}
	if err := a.publishAgents(ctx); err != nil {
		return err
	}
	if err := a.publishMissing(ctx); err != nil {
		return err
	}
	if err := a.publishScratch(ctx); err != nil {
		return err
	}
	if err := a.browse.publish(ctx); err != nil {
		return err
	}
	if err := a.publishVoice(ctx); err != nil {
		return err
	}
	a.turns.Go(func() { a.browse.resume(ctx) })
	a.turns.Go(func() { <-ctx.Done(); a.browse.shutdown(context.Cause(ctx)) })
	if a.PriceCache != "" {
		a.cachedPricesFirst(ctx)
	}
	if book, err := a.loadPriceBook(ctx); err == nil {
		a.priceBook.Store(book)
	}
	if err := a.placeProjects(ctx); err != nil {
		return err
	}
	if err := a.startBridges(ctx); err != nil {
		return err
	}
	a.turns.Go(func() { a.projectsLoop(ctx) })
	a.turns.Go(func() { a.shareLoop(ctx) })
	a.turns.Go(func() { a.exitsLoop(ctx) })
	a.turns.Go(func() { a.exitDiscoveryLoop(ctx) })
	a.turns.Go(func() { a.exitHostLoop(ctx) })
	for _, collection := range []string{providers, agents, ownsOff} {
		a.turns.Go(func() { a.exitLendingLoop(ctx, collection) })
	}
	a.turns.Go(func() { a.warmTranscripts(ctx) })
	a.turns.Go(func() { a.historyLoop(ctx) })
	a.turns.Go(func() { a.elsewhereLoop(ctx) })
	a.turns.Go(func() { a.backgroundLoop(ctx) })
	if a.TerminalHolds != "" {
		a.turns.Go(func() { a.terminalTitleLoop(ctx) })
		a.turns.Go(func() { a.retireArchivedTerminals(ctx) })
	}
	a.turns.Go(func() { a.taskReadLoop(ctx) })
	a.turns.Go(func() { a.loadingLoop(ctx) })
	a.turns.Go(func() { a.processesLoop(ctx) })
	if a.DataDir != "" {
		a.startResources(ctx)
		a.turns.Go(func() { a.wakesLoop(ctx) })
	}
	a.turns.Go(func() { a.turnScanLoop(ctx) })
	a.turns.Go(func() { a.ledgerLoop(ctx) })
	a.turns.Go(func() { a.followLoop(ctx) })
	a.turns.Go(func() { a.searchLoop(ctx) })
	a.turns.Go(func() { a.devicesLoop(ctx) })
	a.turns.Go(func() { a.outboxLoop(ctx) })
	a.turns.Go(func() { a.retryLoop(ctx) })
	a.turns.Go(func() { a.watchLoop(ctx) })
	a.turns.Go(func() { a.promptLoop(ctx) })
	a.turns.Go(func() { a.childArchiveLoop(ctx) })
	if err := a.failPrepares(ctx); err != nil {
		return err
	}
	a.turns.Go(func() { a.prepareLoop(ctx) })
	if err := a.convertLegacyProviders(ctx); err != nil {
		return err
	}
	a.turns.Go(func() { a.keysLoop(ctx) })
	a.turns.Go(func() { a.secretsLoop(ctx) })
	a.turns.Go(func() { a.providerSyncLoop(ctx) })
	a.turns.Go(func() { a.providerCleanupLoop(ctx) })
	a.turns.Go(func() { a.accountCleanupLoop(ctx) })
	a.turns.Go(func() { a.skillsSyncLoop(ctx) })
	a.turns.Go(func() { a.skillSettingsSyncLoop(ctx) })
	a.turns.Go(func() { a.skillsReconcileLoop(ctx) })
	if a.ListModels {
		a.turns.Go(func() { a.listingLoop(ctx) })
	}
	a.turns.Go(func() { a.relaySyncLoop(ctx) })
	a.turns.Go(func() { a.voiceSyncLoop(ctx) })
	a.turns.Go(func() { a.tokenSyncLoop(ctx) })
	a.turns.Go(func() { a.childDefaultsSyncLoop(ctx) })
	a.turns.Go(func() { a.antigravitySyncLoop(ctx) })
	a.turns.Go(func() { a.routerSyncLoop(ctx) })
	a.turns.Go(func() { a.routerOfferLoop(ctx) })
	a.turns.Go(func() { a.voiceRouteLoop(ctx) })
	a.turns.Go(func() { a.cloudflareSyncLoop(ctx) })
	a.turns.Go(func() { a.cloudflareLoop(ctx) })
	if a.PriceCache != "" {
		a.turns.Go(func() { a.pricesLoop(ctx) })
	}
	a.mu.Lock()
	a.runCtx = ctx
	a.mu.Unlock()
	for _, gen := range a.gens.all() {
		a.startGeneration(ctx, gen)
	}
	if a.mgr != nil {
		if err := a.mgr.publishCatalog(ctx); err != nil {
			return err
		}
		// Before the turns the last Node left are followed, which need
		// their agents.
		if err := a.mgr.recoverOperations(ctx); err != nil {
			return err
		}
		a.mgr.reconcile(ctx)
		a.turns.Go(func() { a.mgr.loop(ctx) })
		a.turns.Go(func() { a.mgr.runOperations(ctx) })
		a.turns.Go(func() { a.mgr.latestLoop(ctx) })
	}
	a.turns.Go(func() { a.accountsLoop(ctx) })
	a.turns.Go(func() { a.probeLocalAccounts(ctx, "", false) })
	a.recoverReplies(ctx)
	if err := a.recoverTurns(ctx); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-a.wake:
		}
		a.mu.Lock()
		dirty := a.dirty
		a.dirty = map[string]struct{}{}
		a.mu.Unlock()
		for id := range dirty {
			if err := a.step(ctx, id); err != nil && ctx.Err() == nil {
				return err
			}
		}
	}
}

func (a *App) publishAgents(ctx context.Context) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		mode, err := loadAntigravity(tx)
		if err != nil {
			return err
		}
		a.antigravityACP.Store(usesACP(mode))
		a.mu.Lock()
		models := maps.Clone(a.models)
		ownProviders := maps.Clone(a.ownProviders)
		commandLists := maps.Clone(a.agentCommands)
		a.mu.Unlock()
		for _, o := range a.offeredNow() {
			gen := a.gens.currentOf(o.ID)
			if gen == nil {
				continue
			}
			cur := &apppb.Agent{}
			b, _, err := tx.Get(agents, o.ID)
			if err != nil {
				return err
			}
			if err := proto.Unmarshal(b, cur); err != nil {
				return err
			}
			off, err := ownOff(tx, o.ID)
			if err != nil {
				return err
			}
			hidden, err := hiddenOwnProviders(tx, o.ID)
			if err != nil {
				return err
			}
			_, compact := as[Compactor](o.Agent)
			_, ownProvidersSupported := as[ModelCataloger](o.Agent)
			_, signIn := as[SignIner](gen.Agent)
			inline, _ := as[Interleaving](o.Agent)
			_, running := as[Running](o.Agent)
			_, stops := as[Stopping](o.Agent)
			_, fork := as[Forking](o.Agent)
			terminal, _ := as[TerminalAgent](o.Agent)
			state, problem := cur.GetState(), cur.GetProblem()
			if _, ok := as[Accounted](o.Agent); !ok {
				// Nothing to ask: it is ready as offered.
				state = apppb.AgentState_AGENT_STATE_READY
			}
			ownHiddenProviders := []string(nil)
			shownModels := models[o.ID]
			if ownProvidersSupported {
				ownHiddenProviders = sortedKeys(hidden)
				shownModels = visibleOwnModels(shownModels, ownProviders[o.ID], hidden)
			}
			b, err = proto.Marshal(&apppb.Agent{Id: o.ID, Name: o.Name, Permissions: levelsOf(o.Agent), Models: shownModels,
				Commands: commandLists[o.ID], ProviderDialects: a.dialects(o.ID), ClaudeAccount: a.claudeAccount(o.ID), AgentAccounts: a.supportsAgentAccounts(o.ID), AgentAccountSwitch: a.supportsAgentAccountSwitch(o.ID), Resume: a.resume(o.ID), Compact: compact, Account: cur.GetAccount(),
				State: state, Problem: problem, OwnOff: off, OwnHiddenProviders: ownHiddenProviders,
				OwnProvidersSupported: ownProvidersSupported, OwnProviders: ownProviders[o.ID], InlineFiles: inline != nil && inline.Interleaves(),
				NewWorkDisabled: antigravityOff(o.ID, usesACP(mode)), Installation: gen.Installation, Generation: gen.N, Version: cur.GetVersion(), Restrictions: cur.GetRestrictions(), CheckedMs: cur.GetCheckedMs(), SignIn: signIn, Processes: running, Stops: stops && running, Fork: fork, Terminal: terminal != nil, SessionCapabilities: capabilitiesFor(o.ID, o.Agent)})
			if err != nil {
				return err
			}
			if err := tx.Put(agents, o.ID, b); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *App) publishMissing(ctx context.Context) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		for _, m := range a.Missing {
			b, err := proto.Marshal(&apppb.MissingAgent{Id: m.ID, Name: m.Name})
			if err != nil {
				return err
			}
			if err := tx.Put(missingAgents, m.ID, b); err != nil {
				return err
			}
		}
		return nil
	})
}

// touch asks Run to look at session id. It may be called before the change
// that prompted it commits: Run reads the session in a later transaction.
func (a *App) touch(id string) {
	a.mu.Lock()
	a.dirty[id] = struct{}{}
	a.mu.Unlock()
	select {
	case a.wake <- struct{}{}:
	default:
	}
}
