import { clone, create } from "@bufbuild/protobuf";
import {
  type DeviceStore,
  KeptDevice,
  memoryDeviceStore,
  type PairTarget,
  type StoredDevice,
} from "@openvandra/keywire/nodekit";
import { type LogSubscription, type Mirror, type Remote, State } from "@openvandra/keywire/state";
import type { Shared, StartChoice } from "@vandra/app";
import {
  type Agent,
  type AgentInstallations,
  API,
  AppCommands,
  type Attachment,
  CHILD_DEFAULTS_ID,
  type ChildDefaults,
  type ChildDefaultsInit,
  type Connection,
  type Device,
  type Directories,
  DOMAIN,
  decodeHourUsage,
  decodeQueue,
  decodeTurn,
  findFiles,
  getProviderAdminUI,
  giveSecret,
  type HourUsage,
  type Item,
  listDirectories,
  listProviderCatalog,
  listProviderModels,
  mergeRows,
  type NodeRow,
  type NodeRows,
  openDictation,
  openTerminal,
  type openWorkspaceTerminal,
  type Pairing,
  PRICES,
  type Prices,
  type Project,
  type Provider,
  type ProviderLimits,
  type ProviderTarget,
  ProviderTargetSchema,
  type QueuedMessage,
  queueCollection,
  ReachSchema,
  type Request,
  type RouterInfo,
  type RouterSettings,
  readBranch,
  removeVoice,
  resolveProvider,
  type SentMessage,
  type Session,
  type SessionCommands,
  type SessionUsage,
  saveChildDefaults,
  saveVoice,
  scopedId,
  setProjectChildDefaults,
  setRouter,
  signInProvider,
  type Turn,
  transcriptLog,
  turnId,
  turnsCollection,
  USAGE_HOURS,
  VOICE,
  type Voice,
  type VoiceSetting,
} from "@vandra/app";
import { platform } from "nsh";
import { NodeDrafts, recoverDraft } from "../draft-box.ts";
import { localSendsFor } from "../local-sends.ts";
import { canEditQueued } from "../queue-message.ts";
import { deviceName } from "../shared/devices.ts";
import type { Route } from "../shared/network.ts";
import { ownerOS } from "../shared/ownerOS.ts";
import type { TerminalDisplayFacts } from "../shared/terminalProtocol.ts";
import { AccountSwitches } from "./account-switches.ts";
import { parseAppKey } from "./app-key.ts";
import { NativeBridges } from "./bridges.ts";
import { NativeBrowser } from "./browser.ts";
import { ForkCommands, SessionCreation } from "./creation.ts";
import { type DecodedRows, Decoding } from "./decoding.ts";
import {
  type CommandActionMap,
  CommandTracker,
  DecisionCommands,
  type DeviceCommand,
  type DeviceOperation,
  type TrackedCommand,
} from "./device-commands.ts";
import { deviceOS } from "./device-os.ts";
import type { Drafts } from "./drafts.ts";
import { editablePoints, type FailedDeleteTarget } from "./edit.ts";
import { ExitClient } from "./exits.ts";
import {
  type Attached,
  downloadName,
  FileDownload,
  MAX_FILE_BYTES,
  ownerSessionAttachments,
  sendFile,
  Upload,
  validateMessage,
} from "./files.ts";
import { forgetPairing } from "./forget-pairing.ts";
import { NativeGuest } from "./guest.ts";
import { itemStartsTurn } from "./history-fill.ts";
import type { PairingStore } from "./identity-store.ts";
import { nameOf } from "./interface.ts";
import { pairingTarget } from "./invite.ts";
import { latestSession } from "./latest-session.ts";
import { followLive } from "./live.ts";
import { type LocalNode, localNodeTarget } from "./local-node.ts";
import { MachineSearch } from "./machine-search.ts";
import {
  type ImageState,
  MAX_IMAGE,
  offlineMediaRemote,
  readImageDataUri,
  TranscriptMedia,
} from "./media.ts";
import { NativeMentions } from "./mentions.ts";
import { type NearbyNode, nearbyTarget } from "./nearby.ts";
import { NetworkSettingsClient } from "./network-settings.ts";
import { NetworkStore, type PeerLinkInfo, type RosterOwnerEntry } from "./network-store.ts";
import { NEW_DRAFT, NewStarts } from "./new-start.ts";
import { type NodeStore, providerLimits } from "./node-store.ts";
import type { OpenSharedInvite } from "./open-shared.ts";
import { hex, type Outbox, type Unsent } from "./outbox.ts";
import { ownModelUnavailable } from "./own-model.ts";
import { pairIdentity } from "./pair.ts";
import { addressTarget } from "./pair-address.ts";
import { reachTarget } from "./pair-reach.ts";
import { type PluginMemory, PluginsClient } from "./plugins.ts";
import { measured, subscriberStages } from "./profile.ts";
import { ProjectClient } from "./projects.ts";
import { NodeDialers, reconnectEndpoint } from "./reconnect.ts";
import { clearOutboxStorage, discardOutboxes, discoveringOutboxes } from "./removed-messages.ts";
import { permissionChoice, type QuestionResponses, questionsChoice } from "./requests.ts";
import { secretChoice } from "./secret-request.ts";
import {
  archivable,
  fitsTitle,
  hasListedDescendants,
  type RecoveryAction,
  requireRecovery,
} from "./session-actions.ts";
import {
  type CachedSession,
  readingTarget,
  type ScrollPosition,
  SessionCache,
  type SessionCacheOptions,
} from "./session-cache.ts";
import { accessLost } from "./settings-mirrors.ts";
import { SharingClient } from "./sharing.ts";
import type { SidebarNode } from "./sidebar-catalog.ts";
import { SidebarSeenStore } from "./sidebar-seen.ts";
import { startAnswer } from "./start-request.ts";
import { nativeStateOptions } from "./state-options.ts";
import {
  CancelledError,
  COMMAND_TIMEOUT_MS,
  commandWithin,
  READ_TIMEOUT_MS,
  readWithin,
  STORE_TIMEOUT_MS,
  TimeoutError,
  within,
  withinControl,
  withSignal,
} from "./timeout.ts";
import type { TopologyMachine } from "./topology.ts";
import { LiveHandoff, Transcript } from "./transcript.ts";
import { collectTranscriptImages } from "./transcript-images.ts";
import { WorktreeClient } from "./worktrees.ts";
import { guardWrites, type WriteGuard, type Writes } from "./write-guard.ts";

export type SessionOperation =
  | RecoveryAction
  | "rename"
  | "archive"
  | "unarchive"
  | "compact"
  | "unqueue"
  | "edit-queued"
  | "reorder"
  | "rewind"
  | "dismiss";

export interface LockedNode {
  readonly node: NodeStore;
  readonly key: string;
  readonly remote: Remote;
  readonly generation: number;
}

// Keep the public identifiers out of the view and never retain a private key here.
function deviceIdentity({ network, node, sealed }: StoredDevice): string {
  if (!network || !node || !sealed?.publicKey) return "";
  return [network, node, sealed.publicKey].map((key) => hex(key)).join("/");
}

function pendingIdentity(saved: Awaited<ReturnType<DeviceStore["load"]>>): string {
  return saved && !saved.records.length ? deviceIdentity(saved.device) : "";
}

export interface Snapshot {
  pendingPairing?: boolean;
  pairingVersion?: number;
  phase: "unpaired" | "pairing" | "paired" | "restoring";
  code: string;
  connected: boolean;
  sidebarNodes: SidebarNode[];
  sessions: Session[];
  agents: Agent[];
  providers: Provider[];
  voice?: Voice;
  routers?: RouterInfo[];
  limits?: ReadonlyMap<string, ProviderLimits>;
  routerSettings?: RouterSettings;
  // Whether this Node's settings may be written: see write-guard.ts.
  writes?: Writes;
  voiceCommand?: TrackedCommand<"save" | "remove">;
  offeredCommands: ReadonlyMap<string, SessionCommands>;
  usage: SessionUsage[];
  hours?: HourUsage[];
  hoursStatus: "idle" | "loading" | "ready" | "error";
  hoursError: string;
  hoursFailed: number;
  hoursSyncing: boolean;
  prices?: Prices;
  childDefaults?: ChildDefaults;
  projectDefaults: ReadonlyMap<string, ChildDefaults>;
  turnRecords: readonly Turn[];
  turnsReady: boolean;
  replyHistoryReady: boolean;
  itemOffsets: ReadonlyMap<string, bigint>;
  transcriptEpoch: Uint8Array;
  transcriptRevision?: number;
  transcriptBase: bigint;
  projects: Project[];
  devices: Device[];
  sessionCommands: ReadonlyMap<string, TrackedCommand<SessionOperation>>;
  sessionCommandActions?: CommandActionMap<SessionOperation>;
  ownCommands: ReadonlyMap<string, TrackedCommand<"configure">>;
  providerCommands: ReadonlyMap<string, TrackedCommand<"save" | "delete">>;
  providerCommandActions?: CommandActionMap<"save" | "delete">;
  deviceCommands: ReadonlyMap<string, DeviceCommand>;
  deviceCommandActions?: CommandActionMap<DeviceOperation>;
  nodeId: string;
  nodeResourceId: string;
  machines: readonly { node: string; name: string; offline?: boolean }[];
  networkId: string;
  sessionsReady: boolean;
  nodeName: string;
  nodeOS: string;
  route?: Route;
  rtt?: number;
  relays: string[];
  topology: TopologyMachine[];
  connections: ReadonlyMap<string, readonly Connection[]>;
  pairings: NodeRow<Pairing>[];
  pairingCommands: ReadonlyMap<string, TrackedCommand<"allow" | "deny">>;
  installations: ReadonlyMap<string, AgentInstallations>;
  networkName: string;
  ownKey: string;
  requests: Request[];
  selected: string;
  sessionInvalidated?: boolean;
  queued?: number;
  queueEntries?: readonly QueuedMessage[];
  sent?: readonly SentMessage[];
  queueStarting?: QueuedMessage;
  items: Item[];
  liveIds: readonly string[];
  attachments: Readonly<Record<string, readonly Attachment[]>>;
  media: Readonly<Record<string, ImageState>>;
  mediaGeneration: number;
  catchingUp: boolean;
  error: string;
  unsent: Unsent[];
  moreHistory: boolean;
  loadingHistory: boolean;
  historyLimited: boolean;
  scrollPosition?: ScrollPosition;
}

// Opposite changes to the same resource share a lock. Keep the actual
// operation for status, cancellation and checking its original command ID.
class OpposingWrites<Op extends string> extends CommandTracker<Op> {
  constructor(
    changed: () => void,
    private readonly pair: readonly [Op, Op],
  ) {
    super(changed);
  }
  override async run(...args: Parameters<CommandTracker<Op>["run"]>) {
    const [node, key, op] = args;
    const [first, second] = this.pair;
    const other = op === first ? second : op === second ? first : undefined;
    const phase = other && this.get(node, key, other)?.phase;
    if (phase === "pending" || phase === "uncertain")
      throw new Error("Check the previous command's outcome before making another change.");
    return super.run(...args);
  }
  override abandon(node: string, key: string, op?: Op) {
    return this.dismissNotice(node, key, op);
  }
}

// A reconnect retains pending outcomes. A removed Node (even if later
// readmitted with the same key) must not inherit locks or private errors.
function nodeCommands(
  changed: () => void,
  target: () => {
    remote: Remote | undefined;
    current: () => boolean;
  },
) {
  const session = new CommandTracker<SessionOperation>(changed);
  const forks = new ForkCommands(target);
  const own = new CommandTracker<"configure">(changed);
  const provider = new OpposingWrites<"save" | "delete">(changed, ["save", "delete"]);
  const device = new OpposingWrites<DeviceOperation>(changed, ["keep", "revoke"]);
  const voice = new CommandTracker<"save" | "remove">(changed);
  return {
    session,
    forks,
    own,
    provider,
    device,
    voice,
    creation: new SessionCreation(),
    clearRecoveries() {
      forks.clear();
      device.clear();
      provider.clear();
    },
    snapshot: (node: string) => {
      const connection = target();
      return {
        sessionCommands: session.snapshot(node),
        sessionCommandActions: session.actions(node),
        deviceCommands: device.snapshot(node),
        deviceCommandActions: device.actions(node, { ...connection, group: "device" }),
        ownCommands: own.snapshot(node),
        providerCommands: provider.snapshot(node),
        providerCommandActions: provider.actions(node, { ...connection, group: "provider" }),
        voiceCommand: voice.snapshot(node).get("voice"),
      };
    },
  };
}

// The two mounted composers each subscribe once. Keep their subscriptions
// while switching to the creation history of this Node's current admission.
function activeCreation() {
  let active = new SessionCreation();
  let stop: (() => void) | undefined;
  const listeners = new Set<Parameters<SessionCreation["watch"]>[0]>();
  const view = {
    snapshot: active.snapshot,
    watch(listener: Parameters<SessionCreation["watch"]>[0]) {
      listeners.add(listener);
      listener(view.snapshot);
      return () => {
        listeners.delete(listener);
      };
    },
    attach(remote?: Remote, node = "", next = new SessionCreation()) {
      stop?.();
      // Switching the visible tracker leaves its Node's creation in flight.
      active = next;
      active.attach(remote, node);
      stop = active.watch((snapshot) => {
        view.snapshot = snapshot;
        for (const listener of listeners) listener(snapshot);
      });
    },
    create: (...args: Parameters<SessionCreation["create"]>) => active.create(...args),
    check: () => active.check(),
    abandon: () => active.abandon(),
  };
  return view;
}

export class NativeClient {
  // What the mirrors tell of at once is one change of the snapshot.
  #decodeError: { background: boolean; message: string } | undefined;
  readonly #decoding = new Decoding(
    (tell) => this.#together(tell),
    (error, background) => {
      const message = String(error);
      const shown = this.#gathered?.error ?? this.snapshot.error;
      if (background && shown) return;
      this.#decodeError = { background, message };
      this.#update({ error: message });
    },
    (background) => {
      if (this.#decodeError?.background !== background) return;
      const own = this.#decodeError.message;
      this.#decodeError = undefined;
      const shown = this.#gathered?.error ?? this.snapshot.error;
      if (shown === own) this.#update({ error: "" });
    },
  );
  readonly #backgroundDecoding = this.#decoding.background();
  #gathered: Partial<Snapshot> | undefined;
  readonly accountSwitches = new AccountSwitches();
  readonly bridges = new NativeBridges();
  readonly mentions = new NativeMentions(this.#backgroundDecoding);
  readonly projectSettings = new ProjectClient(this.#decoding);
  readonly worktrees = new WorktreeClient();
  readonly creation = activeCreation();
  // Where each message not sent yet starts its conversation.
  readonly starts = new NewStarts();
  readonly sharing = new SharingClient();
  readonly browser = new NativeBrowser();
  readonly exits = new ExitClient();
  readonly networkSettings = new NetworkSettingsClient();
  readonly plugins: PluginsClient;
  readonly sidebarSeen: SidebarSeenStore;
  readonly machineSearch = new MachineSearch(this.#backgroundDecoding);
  snapshot: Snapshot = {
    pairingVersion: 0,
    phase: "unpaired",
    code: "",
    connected: false,
    sidebarNodes: [],
    sessions: [],
    agents: [],
    providers: [],
    offeredCommands: new Map(),
    usage: [],
    hours: undefined,
    hoursStatus: "idle",
    hoursError: "",
    hoursFailed: 0,
    hoursSyncing: false,
    prices: undefined,
    childDefaults: undefined,
    projectDefaults: new Map(),
    turnRecords: [],
    turnsReady: true,
    replyHistoryReady: false,
    itemOffsets: new Map(),
    transcriptEpoch: new Uint8Array(),
    transcriptBase: 0n,
    projects: [],
    devices: [],
    sessionCommands: new Map(),
    sessionCommandActions: new Map(),
    deviceCommands: new Map(),
    deviceCommandActions: new Map(),
    ownCommands: new Map(),
    providerCommands: new Map(),
    providerCommandActions: new Map(),
    nodeId: "",
    nodeResourceId: "",
    machines: [],
    networkId: "",
    sessionsReady: false,
    nodeName: "",
    nodeOS: "",
    route: undefined,
    relays: [],
    topology: [],
    connections: new Map(),
    pairings: [],
    pairingCommands: new Map(),
    installations: new Map(),
    networkName: "",
    ownKey: "",
    requests: [],
    selected: "",
    items: [],
    liveIds: [],
    attachments: {},
    media: {},
    mediaGeneration: 0,
    catchingUp: false,
    error: "",
    unsent: [],
    moreHistory: false,
    loadingHistory: false,
    historyLimited: false,
    scrollPosition: undefined,
  };
  #guest?: NativeGuest;
  #listeners = new Set<(value: Snapshot) => void>();
  #networkListeners = new Set<(network: NetworkStore | undefined) => void>();
  #network?: NetworkStore;
  // A departed Node is already absent from the snapshot when a reconnect takes over.
  readonly #pendingRemovals = new Map<string, Promise<void>>();
  // The Network left behind while coming back: shown, and never written to.
  #left?: NetworkStore;
  #device?: KeptDevice;
  #commandsByNode = new Map<string, ReturnType<typeof nodeCommands>>();
  #pairingCommands = new DecisionCommands(() => this.#publishPairingCommands());
  #commands(node: string) {
    let current = this.#commandsByNode.get(node);
    if (!current) {
      const commands: ReturnType<typeof nodeCommands> = nodeCommands(
        () => {
          if (this.snapshot.nodeId !== node || this.#commandsByNode.get(node) !== commands) return;
          this.#update(commands.snapshot(node));
        },
        () => {
          // A new connection to the original Node publishes fresh callbacks.
          // An old view cannot dispatch against another Node or admission.
          const owner = this.#network?.node(node);
          return {
            remote: owner?.remote,
            current: () =>
              !!owner &&
              !this.#closed &&
              !this.#forgetting &&
              owner.inRoster &&
              !owner.closed &&
              this.#network?.activeNode() === owner &&
              this.#commandsByNode.get(node) === commands &&
              this.snapshot.nodeId === node &&
              this.snapshot.connected,
          };
        },
      );
      this.#commandsByNode.set(node, commands);
      current = commands;
    }
    return current;
  }
  #dropLocalState() {
    localSendsFor(this).prune(() => false);
    this.accountSwitches.prune(() => false);
    for (const commands of this.#commandsByNode.values()) commands.clearRecoveries();
    this.#commandsByNode.clear();
    this.#pairingCommands.clear();
    this.projectSettings.forgetNode();
  }
  #hours?: DecodedRows<HourUsage>;
  #lastHours?: HourUsage[];
  #unwatchStanding?: () => void;
  #wantsUsage = false;
  #hoursProgressivePublished = false;
  #selectedNode?: Uint8Array<ArrayBuffer>;
  #keptSidebarNodes = new Map<string, SidebarNode>();
  #sidebarCache = new Map<string, SidebarNode>();
  #unwatchPeers?: () => void;
  #unwatchWrites?: () => void;
  #guard?: WriteGuard;
  #writeSources = new Set<string>();
  #unwatchRoster?: () => void;
  #stopLive?: ReturnType<typeof followLive>;
  #liveItems: Item[] = [];
  readonly #handoff = new LiveHandoff();
  #log?: LogSubscription;
  #logErrorTimer?: ReturnType<typeof setInterval>;
  #queue?: Mirror;
  #turns?: DecodedRows<Turn>;
  #turnRecords: Turn[] = [];
  #turnsSynced = false;
  #media?: TranscriptMedia;
  #mediaGeneration = 0;
  #download?: FileDownload;
  #downloadNodeKey = "";
  #nodeOrigin = "";
  #dialers?: NodeDialers;
  #stopReconnect?: ReturnType<typeof reconnectEndpoint>;
  #pairing?: AbortController;
  #pairingDone?: Promise<void>;
  #settlingPairing = false;
  #unconfirmedPairing = false;
  #identityRead?: AbortController;
  #lookup = 0;
  #pendingIdentity = "";
  #pairingVersion = 0;
  #transcript = new Transcript();
  #sessionCache: SessionCache;
  #earlierTimeoutMs: number;
  #currentScrollPosition?: ScrollPosition;
  #closed = false;
  #resuming?: AbortController;
  #checking?: AbortController;
  #suspended = false;
  #restoring: boolean | "pending" = false;
  #retry?: ReturnType<typeof setTimeout>;
  #retryDelay = 500;
  #retryError?: string;
  #offlineSince?: number;
  #comingBack: Promise<void> | undefined;
  // The change of connection under way, and whether the pairing is going.
  #changing: Promise<void> = Promise.resolve();
  #forgetting = false;
  #attaching = false;
  #generation = 0;
  #openSeq = 0;
  #resumeSelected = "";
  #activeGraceMs?: number;

  #localStore?: PairingStore;
  get store(): PairingStore {
    return this.#localStore ?? this.pairingStore;
  }

  // DeviceStore is keywire's existing persistence boundary. This preview's
  // default retains keys only for the lifetime of this client instance.
  constructor(
    private readonly pairingStore: PairingStore = memoryDeviceStore(),
    readonly drafts: Drafts = new NodeDrafts(),
    opts?: {
      pluginMemory?: PluginMemory;
      activeGraceMs?: number;
      earlierTimeoutMs?: number;
      sessionCache?: SessionCacheOptions;
      sidebarSeen?: SidebarSeenStore;
    },
  ) {
    this.plugins = new PluginsClient(opts?.pluginMemory);
    this.sidebarSeen = opts?.sidebarSeen ?? new SidebarSeenStore();
    this.#activeGraceMs = opts?.activeGraceMs;
    this.#earlierTimeoutMs = opts?.earlierTimeoutMs ?? 15_000;
    this.#sessionCache = new SessionCache(opts?.sessionCache);
  }

  /** Records the reader's scroll position for the active conversation without emitting a snapshot. */
  setScrollPosition(nodeId: string, sessionId: string, position: ScrollPosition | undefined): void {
    if (
      !this.#closed &&
      nodeId &&
      sessionId &&
      this.snapshot.nodeId === nodeId &&
      this.snapshot.selected === sessionId
    ) {
      this.#currentScrollPosition = position;
    }
  }

  get network(): NetworkStore | undefined {
    return this.#network;
  }

  watchNetwork(fn: (network: NetworkStore | undefined) => void): () => void {
    this.#networkListeners.add(fn);
    fn(this.#network);
    return () => {
      this.#networkListeners.delete(fn);
    };
  }

  #emitNetwork() {
    for (const fn of [...this.#networkListeners]) fn(this.#network);
  }

  get #activeNode(): NodeStore | undefined {
    return this.#network?.activeNode();
  }

  get #remote(): Remote | undefined {
    return this.#activeNode?.remote;
  }

  /**
   * Whether a Node's conversations can be opened now: paired, and not in the
   * middle of coming back, of changing Nodes or of closing. Each end of the
   * first two publishes.
   */
  get settled(): boolean {
    return (
      !this.#closed &&
      this.snapshot.phase === "paired" &&
      Boolean(this.snapshot.nodeId && this.#remote) &&
      !this.#attaching &&
      !this.#resuming &&
      !this.#forgetting
    );
  }

  watch(fn: (value: Snapshot) => void): () => void {
    if (this.#listeners.size >= 8) throw new Error("Too many client subscribers");
    this.#listeners.add(fn);
    fn(this.snapshot);
    return () => {
      this.#listeners.delete(fn);
    };
  }

  #together(tell: () => void) {
    if (this.#gathered) {
      tell();
      return;
    }
    this.#gathered = {};
    try {
      tell();
    } finally {
      const change = this.#gathered;
      this.#gathered = undefined;
      if (Object.keys(change).length > 0) this.#update(change);
    }
  }

  #rememberPending(identity: string) {
    if (identity !== this.#pendingIdentity) this.#pairingVersion++;
    this.#pendingIdentity = identity;
    if (identity && !this.#forgetting) this.#unconfirmedPairing = false;
  }

  #update(change: Partial<Snapshot>) {
    if (this.#gathered) {
      Object.assign(this.#gathered, change);
      return;
    }
    const active = this.#activeNode;
    if (change.phase === "paired") {
      this.#rememberPending("");
      if (!this.#forgetting) this.#unconfirmedPairing = false;
    }
    this.snapshot = measured("snapshotBuild", () => ({
      ...this.snapshot,
      ...change,
      pendingPairing: !!this.#pendingIdentity,
      pairingVersion: this.#settlingPairing || this.#resuming ? undefined : this.#pairingVersion,
      ...(this.#forgetting ? this.#emptySettings() : {}),
      turnRecords: this.#turnRecords,
      turnsReady:
        !(change.selected ?? this.snapshot.selected) ||
        Boolean(this.#turns?.synced) ||
        this.#turnsSynced,
      itemOffsets: this.#transcript.offsets,
      transcriptEpoch: this.#transcript.epoch,
      transcriptRevision: this.#transcript.revision,
      transcriptBase: this.#transcript.base,
      sessionsReady:
        change.sessionsReady !== undefined
          ? change.sessionsReady
          : active
            ? active.sessions.synced
            : this.snapshot.sessionsReady,
      liveIds: this.#transcript.liveIds(this.#liveItems),
      attachments: this.#transcript.attachments(this.#turnRecords),
      media: this.#media?.states ?? {},
      mediaGeneration: this.#mediaGeneration,
      catchingUp: Boolean(
        (change.selected ?? this.snapshot.selected) &&
          (change.connected ?? this.snapshot.connected) &&
          (this.#handoff.syncing || (change.loadingHistory ?? this.snapshot.loadingHistory)),
      ),
    }));
    this.snapshot.historyLimited ||=
      this.snapshot.itemOffsets.size + this.snapshot.liveIds.length > this.snapshot.items.length;
    this.snapshot.replyHistoryReady = this.replyHistoryReady;
    // Whoever still listens to a client that is closing would act on it.
    if (this.#closed) return;
    let subscriber = 0;
    for (const fn of this.#listeners)
      measured(subscriberStages[subscriber++], () => fn(this.snapshot));
  }

  async pair(invite: string, password?: string): Promise<void> {
    this.cancelRestore();
    const lookup = ++this.#lookup;
    const policy = deviceOS();
    const input = invite.trim();
    const target =
      input.startsWith("vandra:") || input.includes("#")
        ? pairingTarget(input, policy)
        : await addressTarget(input, policy, password);
    if (lookup !== this.#lookup) return;
    return this.#pairTarget(
      target,
      "passwordLoopback" in target && target.passwordLoopback === true,
    );
  }

  async pairRelayCode(
    relay: string,
    code: string,
    password?: string,
    signal?: AbortSignal,
  ): Promise<void> {
    this.cancelRestore();
    const lookup = ++this.#lookup;
    const target = await reachTarget(relay, code, deviceOS(), password, { signal });
    if (signal?.aborted || lookup !== this.#lookup) return;
    return this.#pairTarget(target);
  }

  async pairNearby(node: NearbyNode): Promise<void> {
    this.cancelRestore();
    if (platform.os !== "ios" && platform.os !== "macos")
      throw new Error("Nearby pairing is enabled only on iOS and macOS.");
    return this.#pairTarget(nearbyTarget(node));
  }

  async pairLocal(node: LocalNode, password?: string): Promise<void> {
    this.cancelRestore();
    if (platform.os !== "macos") throw new Error("Local Node pairing is enabled only on macOS.");
    return this.#pairTarget(localNodeTarget(node, deviceOS(), password), true);
  }

  get #canPair() {
    return !this.#closed && !this.#forgetting && this.snapshot.phase === "unpaired";
  }

  async #readIdentity() {
    this.#identityRead?.abort();
    const read = new AbortController();
    this.#identityRead = read;
    try {
      return await within(() => this.store.load(), {
        signal: read.signal,
        ms: STORE_TIMEOUT_MS,
        message: "Reading the saved pairing timed out. Try again.",
        cancelMessage: "Pairing cancelled",
      });
    } finally {
      if (this.#identityRead === read) this.#identityRead = undefined;
    }
  }

  #beginPairing() {
    this.#lookup++;
    const pairing = new AbortController();
    this.#pairing = pairing;
    // A load moves the store's conditional delete to whatever it read. Only
    // a confirmed pending identity or our own completed write may follow it.
    const confirmed = this.#pendingIdentity;
    let written: { identity: string; pending: boolean } | undefined;
    const load = async () => {
      this.#unconfirmedPairing = true;
      const saved = await this.#readIdentity();
      if (!saved) this.#unconfirmedPairing = false;
      else {
        const identity = deviceIdentity(saved.device);
        const pending = saved.records.length === 0;
        const known = pending && confirmed === identity;
        const ours = written && written.identity === identity && written.pending === pending;
        this.#unconfirmedPairing = !identity || !(known || ours);
      }
      return saved;
    };
    const store: DeviceStore = {
      load,
      save: async (device, records) => {
        await this.store.save(device, records);
        // Reusing a replacement device's key does not authorize deleting it.
        if (!this.#unconfirmedPairing)
          written = { identity: deviceIdentity(device), pending: !records.length };
      },
      saveRecords: (records) => this.store.saveRecords(records),
      clear: () => this.store.clear(),
    };
    // A watcher can request deletion as soon as either entry point publishes its phase.
    let done!: (settled: Promise<void>) => void;
    this.#pairingDone = new Promise<void>((resolve) => {
      done = resolve;
    });
    const finish = (settled: Promise<void>) => {
      if (this.#pairing === pairing) this.#pairing = undefined;
      done(settled);
    };
    return { pairing, store, finish };
  }

  // Cancellation releases the UI before a native write necessarily
  // finishes. Do not retry or forget until the final roster is known.
  #settlePairing(work: Promise<void>) {
    this.#pairingVersion++;
    this.#settlingPairing = true;
    return work.finally(() => {
      this.#settlingPairing = false;
      if (!this.#closed) this.#update({});
    });
  }

  async #pairTarget(target: PairTarget, passwordLoopback = false): Promise<void> {
    if (!this.#canPair) throw new Error("Pairing is unavailable");
    if (this.#settlingPairing) throw new Error("Pairing is still finishing. Try again shortly.");
    const { pairing, store, finish } = this.#beginPairing();
    this.#update({ phase: "pairing", error: "", code: "" });
    const admission = withinControl(
      (_, signal) =>
        pairIdentity(target, {
          passwordLoopback,
          app: "vandra",
          domain: DOMAIN,
          name: "Vandra NSH",
          store,
          signal,
          onCode: (code) => {
            if (!signal.aborted && this.#pairing === pairing) this.#update({ code });
          },
        }),
      {
        signal: pairing.signal,
        ms: 120_000,
        timeoutMessage: "Pairing timed out. Check the device list before trying again.",
      },
    );
    let settled = admission.settled;
    try {
      const device = await admission.result;
      if (this.#closed) return;
      if (pairing.signal.aborted) throw new Error("Pairing cancelled");
      await this.#attach(device, pairing.signal);
      if (pairing.signal.aborted) throw new Error("Pairing cancelled");
    } catch (error) {
      await this.#release();
      if (this.#closed) return;
      settled = this.#settlePairing(
        admission.settled.then(async () => {
          try {
            // A fresh load during deletion could authorize clearing a replacement identity.
            if (
              this.#unconfirmedPairing &&
              (pairing.signal.aborted || error instanceof TimeoutError)
            )
              return;
            if (!this.#closed && !this.#forgetting) {
              const saved = await store.load();
              if (!this.#closed && !this.#forgetting) this.#rememberPending(pendingIdentity(saved));
            }
          } catch {
            // A read failure never authorizes deletion.
            this.#rememberPending("");
          }
        }),
      );
      if (!this.#closed)
        this.#update({
          phase: "unpaired",
          code: "",
          connected: false,
          error: pairing.signal.aborted
            ? "Stopped waiting for pairing. Check the device list before trying again."
            : String(error),
        });
    } finally {
      finish(settled);
    }
  }

  async forgetPendingPairing(version: number | undefined): Promise<boolean> {
    const expected = this.#pendingIdentity;
    if (!this.#canPair || !expected) return false;
    if (this.#settlingPairing) {
      this.#update({ error: "Pairing is still finishing. Try again shortly." });
      return false;
    }
    if (version !== this.#pairingVersion) return false;
    this.cancelRestore();
    this.#lookup++;
    this.#update({ phase: "restoring", error: "" });
    try {
      const saved = await this.#readIdentity();
      if (this.#closed) return false;
      this.#rememberPending(pendingIdentity(saved));
      if (this.#pendingIdentity !== expected || version !== this.#pairingVersion)
        throw new Error("The saved pairing changed. Check the device list before trying again.");
      await this.store.clear(hex(saved!.device.sealed.publicKey));
      this.#rememberPending("");
      this.#update({ phase: "unpaired", error: "" });
      return true;
    } catch (error) {
      this.#update({ phase: "unpaired", error: String(error) });
      return false;
    }
  }

  /**
   * Verifies this account has no saved or pending-recovery identity that
   * starting an owned Network would overwrite. Aborts on store read failure.
   */
  async ensureClearForOwned(allowExistingOwn: boolean): Promise<void> {
    if (this.#forgetting || this.#settlingPairing)
      throw new Error("Pairing is still finishing. Try again shortly.");
    this.cancelRestore();
    this.#lookup++;
    const saved = await this.#readIdentity();
    this.#rememberPending(pendingIdentity(saved));
    this.#update({});
    if (!saved) return;
    if (!allowExistingOwn || !saved.records.length) {
      throw new Error(
        "A pairing identity is already saved on this account. Retry pairing to recover it, or revoke and forget it before starting a new Network.",
      );
    }
  }

  async connectOwned(key: string, desktop = false, explicitLocal = false): Promise<void> {
    if (!this.#canPair || this.#settlingPairing) throw new Error("Connecting is unavailable");
    this.cancelRestore();
    const { pairing, store, finish } = this.#beginPairing();
    const check = () => {
      if (pairing.signal.aborted) throw new Error("Connecting was cancelled.");
    };
    this.#update({ phase: "restoring", error: "" });
    const previousStore = this.#localStore;
    const admission = withinControl(
      async () => {
        const { device, records } = parseAppKey(key, desktop);
        let saved = await store.load();
        check();
        const sameBytes = (a: Uint8Array, b: Uint8Array) =>
          a.length === b.length && a.every((byte, i) => byte === b[i]);
        if (
          saved &&
          (!sameBytes(saved.device.network, device.network) ||
            !sameBytes(saved.device.node, device.node))
        ) {
          if (!desktop || !explicitLocal || !saved.records.length) {
            throw new Error(
              "A pairing identity is already saved for another Node. Retry pairing to recover it, or revoke and forget it before starting a new Network.",
            );
          }
          // Start saved Network selects the bundled app device for this run only.
          // Leave the unrelated persistent pairing available for reconnect.
          saved = undefined;
        }
        if (saved && !sameBytes(saved.device.sealed.publicKey, device.sealed.publicKey)) {
          throw new Error(
            "A different device identity is saved for this Node. Reconnect with the saved identity before starting this Network.",
          );
        }
        // A bundled Node retains its own app device across launches.
        const local = desktop && !saved ? memoryDeviceStore() : undefined;
        const kept = await KeptDevice.of(device, records, local ?? this.store, Date.now(), DOMAIN);
        check();
        if (local) this.#localStore = local;
        await store.save(device, records);
        check();
        await this.#attach(kept, pairing.signal);
      },
      { ms: 0, signal: pairing.signal, cancelMessage: "Connecting was cancelled." },
    );
    let settled = admission.settled;
    try {
      await admission.result;
      check();
    } catch (error) {
      this.#localStore = previousStore;
      await this.#release();
      if (pairing.signal.aborted) settled = this.#settlePairing(settled);
      if (!this.#closed) this.#clearPairing({ error: String(error) });
      throw error;
    } finally {
      finish(settled);
    }
  }

  // A failed startup leaves the existing choices available while it retries.
  // The user's choice takes ownership before any asynchronous preparation.
  cancelRestore() {
    if (this.snapshot.phase !== "unpaired") return;
    this.#restoring = false;
    this.#cancelRecovery();
  }

  // A manual choice during the scan invalidates its continuation, even if
  // that choice has not finished resolving an address yet.
  pauseRestore() {
    const retry = this.#restoring;
    this.cancelRestore();
    const generation = this.#generation;
    return (resume: boolean) => {
      if (generation !== this.#generation || this.#closed || this.snapshot.phase !== "unpaired")
        return false;
      if (resume && retry) {
        this.#restoring = retry;
        void this.#recover();
      }
      return true;
    };
  }

  restore(options: { pendingOnly?: boolean } = {}): Promise<void> {
    if (!this.#canPair || this.#settlingPairing) return Promise.resolve();
    this.#lookup++;
    this.#restoring = options.pendingOnly ? "pending" : true;
    this.#retryDelay = 500;
    this.#update({ phase: "restoring", error: "" });
    return this.#recover();
  }

  // Stop both the application retries and keywire's own timers. Closing a
  // NetworkStore detaches its writers synchronously, before any storage wait.
  suspend() {
    this.#suspended = true;
    if (this.#closed || this.#forgetting || (!this.#restoring && this.snapshot.phase !== "paired"))
      return;
    this.#cancelRecovery();
    if (this.#network) void this.#disconnect().catch(() => {});
  }

  resume(): Promise<void> {
    this.#suspended = false;
    this.#retryDelay = 500;
    return this.#recover();
  }

  // A foreground check never takes the client out of its settled state.
  // A fresh wake can supersede a blocked restore, but not a manual attachment.
  checkConnection(immediate = false) {
    if (immediate) this.#suspended = false;
    if (this.#closed || this.#forgetting || this.#suspended || this.#checking) return;
    const network = this.#network;
    if (!network) {
      if (immediate && (!this.#attaching || this.#resuming)) void this.resume();
      return;
    }
    if (this.#attaching || this.#resuming) return;

    // A kept stream can go overdue before Remote.watch reports a transition.
    const online: NodeStore[] = [];
    for (const node of network.nodes.values()) {
      const state = node.remote.state;
      if (state === "connected") online.push(node);
      if (node.connection.connected !== (state === "connected")) {
        node.connection.setRemoteState(state);
        immediate = true;
      }
    }
    if (this.#network !== network) return;
    if (online.length) this.#offlineSince = undefined;
    else {
      // Let ordinary redials run through a full interval and handshake.
      const now = Date.now();
      if (this.#offlineSince === undefined || now < this.#offlineSince) this.#offlineSince = now;
      if (immediate || (network.nodes.size && now - this.#offlineSince >= 50_000))
        void this.resume();
      return;
    }
    if (!immediate) return;

    const check = new AbortController();
    this.#checking = check;
    const active = network.activeNode();
    if (active && !online.includes(active)) this.#redial(active, check.signal);

    const peers = () => new Map(network.transport.peers?.().map((peer) => [hex(peer.key), peer]));
    const before = peers();
    const probes = online.map(async (node) => {
      const peer = before.get(node.key);
      const path = this.#dialers?.to(node.key, peer);
      const answered = await within((sig) => network.transport.syncRoster(node.noiseKey, sig), {
        ms: 3000,
        signal: check.signal,
      }).then(
        () => true,
        () => false,
      );
      return { node, path, answered };
    });
    void Promise.all(probes)
      .then((answers) => {
        if (check.signal.aborted || this.#network !== network) return;
        const current = peers();
        const silent = answers.filter(({ node, path, answered }) => {
          if (answered || network.node(node.key) !== node) return false;
          const peer = current.get(node.key);
          if (peer?.since !== before.get(node.key)?.since) return false;
          return path === this.#dialers?.to(node.key, peer);
        });
        if (
          silent.length === online.length &&
          ![...network.nodes.values()].some(
            (node) => !online.includes(node) && node.remote.state === "connected",
          )
        ) {
          void this.resume();
          return;
        }
        for (const { node, path } of silent) {
          path?.goAway();
          // Let keywire process wentAway before asking for a new path.
          if (node.active) queueMicrotask(() => this.#redial(node, check.signal));
        }
      })
      .finally(() => {
        if (this.#checking === check) this.#checking = undefined;
      });
  }

  #redial(node: NodeStore, signal?: AbortSignal) {
    const network = this.#network;
    if (this.#closed || !network || network.activeNode() !== node || signal?.aborted) return;
    if (this.#device && node.key === hex(this.#device.node)) this.#stopReconnect?.retry();
    void within((sig) => network.transport.ready(node.noiseKey, sig), {
      ms: 10_000,
      signal,
    }).catch(() => {});
  }

  #cancelRecovery() {
    ++this.#generation;
    clearTimeout(this.#retry);
    this.#retry = undefined;
    this.#checking?.abort();
    this.#checking = undefined;
    this.#resuming?.abort();
    this.#resuming = undefined;
    this.#comingBack = undefined;
    this.#attaching = false;
    this.#offlineSince = undefined;
  }

  #recover(): Promise<void> {
    if (
      this.#closed ||
      this.#suspended ||
      this.#forgetting ||
      (!this.#restoring && this.snapshot.phase !== "paired")
    )
      return Promise.resolve();
    this.#cancelRecovery();
    if (this.snapshot.phase === "paired") this.#pairingVersion++;
    const generation = this.#generation;
    this.#resuming = new AbortController();
    const work = this.#resume(generation, this.#resuming.signal).finally(() => {
      if (generation !== this.#generation) return;
      this.#resuming = undefined;
      this.#comingBack = undefined;
      this.#update({});
    });
    if (generation === this.#generation) {
      this.#comingBack = work;
      this.#changing = work;
    }
    return work;
  }

  /**
   * While the client is coming back, what waits until that is over, however it
   * went, and no longer than limit.
   */
  resumed(limit = 10_000): Promise<void> | undefined {
    const work = this.#comingBack;
    if (!work) return undefined;
    return new Promise((resolve) => {
      const timer = setTimeout(resolve, limit);
      const over = () => {
        clearTimeout(timer);
        resolve();
      };
      work.then(over, over);
    });
  }

  async #disconnect(signal?: AbortSignal) {
    this.#together(() => {
      // A refusal may already be on a handle that release is about to discard.
      for (const node of this.#network?.nodes.values() ?? []) node.checkAccess();
      this.#hours?.checkAccess();
      const error = this.#currentSubscriptionError();
      if (error) this.#invalidateOpenSession(String(error));
      else if (
        this.#activeNode &&
        !this.#activeNode.sessions.closed &&
        !this.snapshot.sessionInvalidated
      ) {
        this.#resumeSelected = this.snapshot.selected;
        if (this.snapshot.selected) this.#handoff.restart();
      }
      this.#update({
        connected: false,
        sessionsReady: false,
        topology: this.snapshot.topology.map((machine) => ({
          ...machine,
          connection: "connecting" as const,
        })),
      });
    });
    if (!signal?.aborted) await this.#release(true, signal);
  }

  #checkPairingKey(key?: Uint8Array) {
    if (!key || !this.snapshot.ownKey || hex(key) === this.snapshot.ownKey) return;
    // The old screen can survive a failed attachment to a replacement identity.
    if (!this.#unconfirmedPairing) this.#pairingVersion++;
    this.#unconfirmedPairing = true;
  }

  async #resume(generation: number, signal: AbortSignal) {
    const step = { ms: 10_000, signal };
    try {
      if (this.#network) await this.#disconnect(signal);
      if (generation !== this.#generation) return;
      const saved = await within(() => this.store.load(), step);
      if (generation !== this.#generation) return;
      this.#rememberPending(pendingIdentity(saved));
      this.#checkPairingKey(saved?.device?.sealed?.publicKey);
      if (saved && !saved.records.length) {
        this.#restoring = false;
        this.#clearPairing({
          error:
            "A pairing identity is saved, but admission has not been recovered. Retry with a fresh pairing link to reuse this device. If you forget it, revoke its entry in the existing client first.",
        });
        void this.sidebarSeen.clear();
        return;
      }
      if (this.#restoring === "pending") {
        this.#restoring = false;
        this.#update({ phase: "unpaired" });
        return;
      }
      const device = await within(() => KeptDevice.open(this.store, Date.now(), DOMAIN), step);
      if (generation !== this.#generation) return;
      if (!device) {
        const startup = this.#restoring;
        this.#restoring = false;
        if (startup) {
          this.plugins.clearAll();
          this.#update({ phase: "unpaired", error: "" });
        } else {
          this.#clearPairing({ error: "Saved pairing is unavailable. Pair with your Node again." });
          void this.sidebarSeen.clear();
        }
        return;
      }
      this.#checkPairingKey(device.keypair?.publicKey);
      await this.#attach(device, signal);
      if (generation !== this.#generation) return;
      this.#restoring = false;
      this.#retryDelay = 500;
    } catch (error) {
      if (generation !== this.#generation) return;
      // Even a partially installed connection must stop before the next read.
      this.#letGo();
      if (generation !== this.#generation) return;
      this.#retry = setTimeout(() => {
        if (generation === this.#generation) void this.#recover();
      }, this.#retryDelay);
      this.#retryDelay = Math.min(30_000, this.#retryDelay * 2);
      this.#retryError = String(error);
      this.#update({
        ...(this.#restoring ? { phase: "unpaired" as const } : {}),
        error: this.#retryError,
      });
    }
  }

  /** No connection came: what is shown stays, as of Nodes out of reach. */
  #letGo() {
    if (this.#network) void this.#disconnect().catch(() => {});
    // An unsuccessful open leaves only the plain snapshot, never a closed
    // NetworkStore or the transport and remotes it would still reach.
    this.#left = undefined;
    if (this.#closed) return;
    this.#emitNetwork();
    this.#handoff.clear();
    this.#update({
      connected: false,
      loadingHistory: false,
      topology: this.snapshot.topology.map((machine) => ({
        ...machine,
        connection: "disconnected" as const,
      })),
    });
  }

  async #attach(device: KeptDevice, signal?: AbortSignal) {
    const generation = this.#generation;
    this.#attaching = true;
    try {
      const listing = device.keypair && discoveringOutboxes(hex(device.keypair.publicKey), signal);
      if (listing) {
        await listing;
        if (generation !== this.#generation || this.#closed) return;
      }
      await this.#connect(device, generation, signal);
      if (this.#suspended && generation === this.#generation) this.suspend();
    } catch (error) {
      if (generation === this.#generation) throw error;
    } finally {
      if (generation === this.#generation) {
        this.#attaching = false;
        this.#update({});
      }
    }
  }

  #bindWriteGuard(node: NodeStore | undefined) {
    if (this.#guard && this.#guard !== node?.guard) {
      for (const source of this.#writeSources) this.#guard.want(source, false);
    }
    this.#unwatchWrites?.();
    this.#unwatchWrites = undefined;
    this.#guard = node?.guard;
    if (!node) {
      this.#update({ writes: undefined });
      return;
    }
    for (const source of this.#writeSources) node.guard.want(source, true);
    this.#unwatchWrites = node.guard.watch((writes) => {
      if (this.#activeNode?.key === node.key) this.#update({ writes });
    });
  }

  #attachSubclients(node: NodeStore | undefined, device: KeptDevice | undefined, keepRows = false) {
    if (!node || !device) {
      const scope = keepRows ? this.snapshot.nodeId : "";
      this.networkSettings.attach(undefined, scope);
      this.exits.attach(undefined, scope);
      this.browser.attach(undefined);
      this.bridges.attach(undefined, undefined, scope);
      this.projectSettings.attach(undefined, scope);
      if (scope) this.worktrees.attach(undefined);
      else this.worktrees.clear();
      this.creation.attach(undefined);
      for (const { creation } of this.#commandsByNode.values()) creation.attach(undefined);
      this.sharing.attach(undefined, scope);
      return;
    }
    const remote = node.remote;
    const nodeKey = node.key;
    this.networkSettings.attach(remote, nodeKey);
    this.exits.attach(remote, nodeKey);
    this.browser.attach(remote);
    const peers = async () => {
      const network = this.#network;
      const generation = this.#generation;
      if (!network || network.closed || generation !== this.#generation)
        throw new Error("The Network changed.");
      return network.nodeKeys.flatMap((key) => {
        const entry = network.node(key);
        if (!entry || entry.closed) return [];
        return [
          {
            id: entry.connection.resourceId,
            name: entry.connection.name || "Node",
            remote: entry.remote,
          },
        ];
      });
    };
    this.bridges.attach(remote, peers, nodeKey);
    this.projectSettings.attach(remote, nodeKey);
    this.worktrees.attach(remote, nodeKey);
    this.creation.attach(remote, nodeKey, this.#commands(nodeKey).creation);
    const endpoint = nodeKey === hex(device.node) ? device.url : undefined;
    const origin = endpoint ? new URL(endpoint.replace(/^ws/, "http")).origin : "";
    this.#nodeOrigin = origin;
    this.sharing.attach(
      remote,
      nodeKey,
      create(ReachSchema, {
        network: device.network,
        nodeKey: node.noiseKey,
        endpoints: endpoint ? [endpoint] : [],
      }),
      origin,
    );
  }

  #sidebarNodeFor(node: NodeStore): SidebarNode {
    const kept = this.#keptSidebarNodes.get(node.key);
    const sessions =
      node.sessions.synced || (!kept?.sessions.length && node.sessions.size > 0)
        ? node.sessions.list
        : (kept?.sessions ?? node.sessions.list);
    const projects =
      node.projects.synced || (!kept?.projects.length && node.projects.size > 0)
        ? node.projects.list
        : (kept?.projects ?? node.projects.list);
    const requests =
      node.requests.synced || (!kept?.requests.length && node.requests.size > 0)
        ? node.requests.list
        : (kept?.requests ?? node.requests.list);
    const cached = this.#sidebarCache.get(node.key);
    const name = node.connection.name || "Node";
    const resource = node.connection.resourceId;
    if (
      cached &&
      cached.resource === resource &&
      cached.name === name &&
      cached.sessions === sessions &&
      cached.sessionsReady === node.sessions.synced &&
      cached.projects === projects &&
      cached.requests === requests
    ) {
      return cached;
    }
    const next: SidebarNode = {
      key: node.key,
      resource,
      name,
      sessions,
      sessionsReady: node.sessions.synced,
      projects,
      requests,
    };
    this.#sidebarCache.set(node.key, next);
    if (node.sessions.synced || node.projects.synced || node.requests.synced) {
      this.#keptSidebarNodes.set(node.key, next);
    }
    return next;
  }

  #projectSidebarNodes(): SidebarNode[] {
    const network = this.#network;
    if (!network) return [];
    const activeId = network.activeNodeId;
    const out: SidebarNode[] = [];
    for (const key of network.nodeKeys) {
      if (key === activeId) continue;
      const node = network.node(key);
      if (!node || node.closed) continue;
      out.push(this.#sidebarNodeFor(node));
    }
    return out;
  }

  #projectMachines(
    base: readonly { node: string; name: string; offline?: boolean }[] = this.snapshot.machines,
  ): readonly { node: string; name: string; offline?: boolean }[] {
    const network = this.#network;
    if (!network) return base;
    const byResource = new Map<string, boolean>();
    for (const key of network.nodeKeys) {
      const node = network.node(key);
      if (!node || node.closed || !node.connection.resourceId) continue;
      byResource.set(node.connection.resourceId, !node.connection.connected);
    }
    return base.map((m) => ({
      node: m.node,
      name: m.name,
      ...(byResource.get(m.node) ? { offline: true } : {}),
    }));
  }

  #projectTopology(): TopologyMachine[] {
    const network = this.#network;
    if (!network) return [];
    const out: TopologyMachine[] = [];
    for (const key of network.nodeKeys) {
      const node = network.node(key);
      if (!node || node.closed) continue;
      out.push({
        id: node.key,
        name: node.connection.name || node.key.slice(0, 12),
        os: node.connection.os,
        connection: node.connection.connection,
        route: node.connection.route,
      });
    }
    return out;
  }

  #projectConnections(): Map<string, readonly Connection[]> {
    const network = this.#network;
    const out = new Map<string, readonly Connection[]>();
    if (!network) return out;
    for (const key of network.nodeKeys) {
      const node = network.node(key);
      if (!node || node.closed) continue;
      out.set(key, node.connections.list);
    }
    return out;
  }

  #projectPairings(): NodeRow<Pairing>[] {
    const network = this.#network;
    if (!network) return [];
    const sources: NodeRows<Pairing>[] = [];
    for (const key of network.nodeKeys) {
      const node = network.node(key);
      if (!node || node.closed || !node.pairings.list.length) continue;
      sources.push({
        node: {
          key: node.key,
          name: node.connection.name || node.key.slice(0, 12),
          os: node.connection.os,
        },
        rows: node.pairings.list,
      });
    }
    return mergeRows(sources).sort((a, b) =>
      a.row.startedMs < b.row.startedMs
        ? -1
        : a.row.startedMs > b.row.startedMs
          ? 1
          : a.id.localeCompare(b.id),
    );
  }

  #projectPairingCommands(): ReadonlyMap<string, TrackedCommand<"allow" | "deny">> {
    const network = this.#network;
    const out = new Map<string, TrackedCommand<"allow" | "deny">>();
    if (!network) return out;
    for (const key of network.nodeKeys) {
      for (const [id, command] of this.#pairingCommands.snapshot(key)) {
        out.set(scopedId(key, id), command);
      }
    }
    return out;
  }

  #publishPairingCommands() {
    if (!this.#network) return;
    this.#update({ pairingCommands: this.#projectPairingCommands() });
  }

  #projectActiveCollection(node: NodeStore, kind: string): Partial<Snapshot> {
    const col = node.activeCollections;
    if (!col) return {};
    switch (kind) {
      case "agents":
        return { agents: col.agents.list };
      case "providers":
        return { providers: col.providers.list, limits: providerLimits(col) };
      case "limits":
        return { limits: providerLimits(col) };
      case "usage":
        return { usage: col.usage.list };
      case "prices":
        return { prices: col.prices.entries.get(PRICES) };
      case "childDefaults":
        return { childDefaults: col.childDefaults.entries.get(CHILD_DEFAULTS_ID) };
      case "projectDefaults":
        return { projectDefaults: new Map(col.projectDefaults.entries) };
      case "routers":
        return {
          routers: col.routers.synced || col.routers.size > 0 ? col.routers.list : undefined,
        };
      case "routerSettings":
        return {
          routerSettings:
            col.routerSettings.synced || col.routerSettings.size > 0
              ? col.routerSettings.list[0]
              : undefined,
        };
      case "voice":
        return { voice: col.voice.entries.get(VOICE) };
      case "offeredCommands":
        return { offeredCommands: new Map(col.offeredCommands.entries) };
      case "devices":
        return {
          devices: col.devices.list,
          ...this.#commands(node.key).snapshot(node.key),
        };
      case "installations":
        return { installations: new Map(col.installations.entries) };
      default:
        return {};
    }
  }

  /**
   * Pure single-node projection for the transitional Snapshot: every
   * machine-scoped field comes exclusively from node (or empty/undefined if
   * not yet synced), never carrying over values from the previous Node.
   */
  #projectFullNode(node: NodeStore | undefined, keepHours = false): Partial<Snapshot> {
    if (!node) {
      return {
        connected: false,
        nodeId: "",
        nodeResourceId: "",
        nodeName: "",
        nodeOS: "",
        route: undefined,
        rtt: undefined,
        relays: [],
        sessions: [],
        sessionsReady: false,
        projects: [],
        requests: [],
        agents: [],
        providers: [],
        limits: undefined,
        usage: [],
        hours: undefined,
        prices: undefined,
        childDefaults: undefined,
        projectDefaults: new Map(),
        routers: undefined,
        routerSettings: undefined,
        voice: undefined,
        offeredCommands: new Map(),
        devices: [],
        installations: new Map(),
        writes: undefined,
        unsent: [],
        sessionCommands: new Map(),
        sessionCommandActions: new Map(),
        deviceCommands: new Map(),
        deviceCommandActions: new Map(),
        ownCommands: new Map(),
        providerCommands: new Map(),
        providerCommandActions: new Map(),
        voiceCommand: undefined,
        sidebarNodes: this.#projectSidebarNodes(),
        topology: this.#projectTopology(),
        connections: this.#projectConnections(),
        pairings: this.#projectPairings(),
        pairingCommands: this.#projectPairingCommands(),
      };
    }
    const col = node.activeCollections;
    return {
      connected: node.connection.connected,
      nodeId: node.key,
      nodeResourceId: node.connection.resourceId,
      nodeName: node.connection.name || "Node",
      nodeOS: node.connection.os,
      route: node.connection.route,
      rtt: node.connection.rtt,
      relays: [...node.connection.relays],
      sessions: node.sessions.list,
      sessionsReady: node.sessions.synced,
      projects: node.projects.list,
      requests: node.requests.list,
      agents: col ? col.agents.list : [],
      providers: col ? col.providers.list : [],
      limits: col && providerLimits(col),
      usage: col ? col.usage.list : [],
      ...(keepHours ? {} : { hours: undefined }),
      prices: col ? col.prices.entries.get(PRICES) : undefined,
      childDefaults: col ? col.childDefaults.entries.get(CHILD_DEFAULTS_ID) : undefined,
      projectDefaults: col ? new Map(col.projectDefaults.entries) : new Map(),
      routers: col && (col.routers.synced || col.routers.size > 0) ? col.routers.list : undefined,
      routerSettings:
        col && (col.routerSettings.synced || col.routerSettings.size > 0)
          ? col.routerSettings.list[0]
          : undefined,
      voice: col ? col.voice.entries.get(VOICE) : undefined,
      offeredCommands: col ? new Map(col.offeredCommands.entries) : new Map(),
      devices: col ? col.devices.list : [],
      installations: col ? new Map(col.installations.entries) : new Map(),
      writes: node.guard.writes,
      unsent: node.unsent,
      ...this.#commands(node.key).snapshot(node.key),
      // After a failed resume there is no previous store to seed this one.
      // Keep the same Node's snapshot until each collection reports back.
      ...(keepHours && !this.#left
        ? {
            sessions: this.snapshot.sessions,
            projects: this.snapshot.projects,
            requests: this.snapshot.requests,
            unsent: this.snapshot.unsent,
            agents: this.snapshot.agents,
            providers: this.snapshot.providers,
            limits: this.snapshot.limits,
            usage: this.snapshot.usage,
            prices: this.snapshot.prices,
            childDefaults: this.snapshot.childDefaults,
            projectDefaults: this.snapshot.projectDefaults,
            routers: this.snapshot.routers,
            routerSettings: this.snapshot.routerSettings,
            voice: this.snapshot.voice,
            offeredCommands: this.snapshot.offeredCommands,
            devices: this.snapshot.devices,
            installations: this.snapshot.installations,
          }
        : {}),
      sidebarNodes: this.#projectSidebarNodes(),
      topology: this.#projectTopology(),
      connections: this.#projectConnections(),
      pairings: this.#projectPairings(),
      pairingCommands: this.#projectPairingCommands(),
    };
  }

  async #connect(device: KeptDevice, generation: number, signal?: AbortSignal) {
    if (this.snapshot.networkId && this.snapshot.networkId !== hex(device.network)) {
      this.#clearPairing();
    }
    const preferredKey = hex(this.#selectedNode ?? device.node);
    const pairing = this.#pairing;
    const networkName = device.roster.networkName() || "Network";
    const state = await within(() => State.open(nativeStateOptions), {
      ms: 10_000,
      signal,
      release: (late) => late.close(),
    });
    if (generation !== this.#generation || this.#closed || pairing?.signal.aborted) {
      void state.close().catch(() => {});
      if (!this.#closed && pairing?.signal.aborted) throw new Error("Pairing cancelled");
      return;
    }
    const rawNode = state.node.bind(state);
    state.node = (key) => {
      const remote = rawNode(key);
      guardWrites(remote);
      return remote;
    };
    const dialers = new NodeDialers();
    let transport: ReturnType<KeptDevice["client"]>;
    try {
      transport = device.client({
        app: "vandra",
        extensions: [state.extension()],
        events: null,
        dialers,
        onError: (error) => {
          if (generation === this.#generation && this.#network?.state === state)
            this.#update({ error: String(error) });
        },
      });
    } catch (error) {
      void state.close().catch(() => {});
      throw error;
    }

    const ownKey = hex(device.keypair.publicKey);
    const networkId = hex(device.network);
    if (this.snapshot.ownKey !== ownKey || this.snapshot.networkId !== networkId)
      this.#pendingRemovals.clear();
    const interrupted = [...this.#pendingRemovals.keys()];
    if (this.snapshot.ownKey && this.snapshot.ownKey !== ownKey)
      this.accountSwitches.prune(() => false);
    this.plugins.bindIdentity(networkId, ownKey);
    this.#sessionCache.clearOtherNetworks(networkId);
    this.sidebarSeen.clearOtherNetworks(networkId);
    const current = (): boolean => !this.#closed && !this.#forgetting && this.#network === network;
    const reportRemoval = (error: unknown) => {
      if (current()) this.#update({ error: String(error) });
    };
    const recoverRemoved = async (texts: ReadonlyMap<string, string>, signal?: AbortSignal) => {
      const draft = `${networkId}/${NEW_DRAFT}`;
      return this.drafts.recover(
        draft,
        texts,
        (text) => recoverDraft(this.drafts, draft, [{ text }]),
        current,
        signal,
      );
    };
    const network = new NetworkStore({
      state,
      transport,
      decoding: this.#decoding,
      networkId,
      networkName,
      ownKey,
      recoverRemoved: { current, save: recoverRemoved, stored: () => this.drafts.recovered() },
      activeGraceMs: this.#activeGraceMs,
      held: this.#left?.networkId === networkId ? this.#left : undefined,
      onBaseData: (node, kind) => {
        if (this.#network !== network) return;
        const activeId = network.activeNodeId;
        if (kind === "connections") {
          this.#update({ connections: this.#projectConnections() });
          return;
        }
        if (kind === "pairings") {
          this.#update({ pairings: this.#projectPairings() });
          return;
        }
        if (node[kind].closed) {
          // No unsynced successor may fall back to this collection's old rows.
          const kept = this.#keptSidebarNodes.get(node.key);
          if (kept) this.#keptSidebarNodes.set(node.key, { ...kept, [kind]: [] });
          this.#sidebarCache.delete(node.key);
          if (kind === "sessions") {
            this.#sessionCache.clearNode(networkId, node.key);
            if (node.key === activeId && this.snapshot.selected) {
              this.#invalidateOpenSession("This conversation is no longer available.");
            }
          }
        }
        if (node.key === activeId) {
          if (kind === "sessions")
            this.#update({ sessions: node.sessions.list, sessionsReady: node.sessions.synced });
          else if (kind === "projects") this.#update({ projects: node.projects.list });
          else if (kind === "requests") this.#update({ requests: node.requests.list });
        } else {
          this.#update({ sidebarNodes: this.#projectSidebarNodes() });
        }
        if (kind === "sessions" && node.sessions.closed)
          this.sidebarSeen.clearNode(networkId, node.key);
      },
      onActiveData: (node, kind) => {
        if (this.#network !== network) return;
        // A provider mirror can lose access independently of the connection,
        // including while this Node is still subscribed in the background.
        const denied = kind === "providers" && node.activeCollections?.providers.closed;
        if (denied) this.#commandsByNode.get(node.key)?.provider.pruneNodes(new Set());
        if (node.key !== network.activeNodeId) return;
        const partial = this.#projectActiveCollection(node, kind);
        if (denied) {
          partial.providerCommands = new Map();
          partial.providerCommandActions = new Map();
        }
        if (Object.keys(partial).length > 0) this.#update(partial);
      },
      onConnectionChange: (node, changed) => {
        if (this.#network !== network) return;
        const update: Partial<Snapshot> = {};
        if (node.key === network.activeNodeId) {
          if (changed.has("connected")) {
            update.connected = node.connection.connected;
            // Reusing the handles need not produce a history reset before
            // the new live stream announces that it is empty.
            if (!update.connected && this.snapshot.selected) this.#handoff.restart();
            this.#media?.setConnected(update.connected);
            if (node.connection.connected) update.error = node.outboxLate;
            else if (this.#transcript.loading) {
              this.#transcript.cancelLoad();
              update.loadingHistory = false;
            }
            Object.assign(update, this.#usageConnection(node.connection.connected));
          }
          if (changed.has("route")) update.route = node.connection.route;
          if (changed.has("rtt")) update.rtt = node.connection.rtt;
          if (changed.has("name")) update.nodeName = node.connection.name || "Node";
          if (changed.has("os")) update.nodeOS = node.connection.os;
          if (changed.has("relays")) update.relays = [...node.connection.relays];
          if (changed.has("resourceId")) update.nodeResourceId = node.connection.resourceId;
        }
        if (
          changed.has("connection") ||
          changed.has("connected") ||
          changed.has("route") ||
          changed.has("name") ||
          changed.has("os")
        ) {
          update.topology = this.#projectTopology();
          update.machines = this.#projectMachines();
        }
        if (Object.keys(update).length > 0) this.#update(update);
        if (
          node.key === network.activeNodeId &&
          changed.has("connected") &&
          node.connection.connected &&
          this.#resumeSelected
        ) {
          queueMicrotask(() => {
            if (this.#network !== network || node !== network.activeNode()) return;
            const selected = this.#resumeSelected;
            if (selected && !this.#closed && this.snapshot.connected) this.#open(selected, true);
          });
        }
      },
      onOutboxChange: (node) => {
        if (this.#network !== network || node.key !== network.activeNodeId) return;
        this.#update({ unsent: node.unsent });
      },
      onOutboxError: (node, error) => {
        if (this.#network !== network || node.key !== network.activeNodeId) return;
        if (error || this.snapshot.error === node.outboxLate)
          this.#update({ error: String(error) });
      },
      onNodeRemoved: (node) => {
        this.bridges.remove(node.connection.resourceId);
        this.#keptSidebarNodes.delete(node.key);
        this.#sidebarCache.delete(node.key);
        this.#sessionCache.clearNode(networkId, node.key);
        this.sidebarSeen.clearNode(networkId, node.key);
      },
      onSessionsRemoved: (node, ids) => {
        if (this.#network !== network) return;
        for (const removedId of ids) {
          this.#sessionCache.delete(networkId, node.key, removedId);
          if (node.sessions.allDecoded) this.sidebarSeen.delete(networkId, node.key, removedId);
          if (node.key === network.activeNodeId && this.snapshot.selected === removedId) {
            this.#invalidateOpenSession("This conversation is no longer available.");
          }
        }
      },
    });

    this.#network = network;
    this.#dialers = dialers;
    this.#device = device;
    this.#pairingVersion++;
    this.mentions.attachNetwork(network);
    // A transport interruption leaves standing intact. A revoked or expired
    // identity loses access even if closing the transport takes a long time.
    // A first open can have a key but no roster records yet. Keywire
    // reports that empty initial state as expired. No rows are trusted or
    // restored in this case. Leave the initial write guard in place.
    let awaitingRoster = !this.snapshot.networkId && !device.roster.owners().length;
    const stopStanding = device.watch?.(({ standing }) => {
      if (awaitingRoster && standing === "expired") return;
      if (standing === "ok" || this.#network !== network || this.#forgetting) return;
      this.#restoring = false;
      this.#cancelRecovery();
      void this.drafts.clearNetwork(networkId).catch(() => {
        console.warn("Revoked drafts could not be removed from storage.");
      });
      const nodes = [...network.nodeKeys, hex(device.node), ...this.#pendingRemovals.keys()];
      void this.#release().catch(() => {});
      void discardOutboxes(ownKey, nodes);
      this.#localStore = undefined;
      this.#clearPairing({ error: "Access to this Network has ended." });
      void this.sidebarSeen.clear();
    });
    awaitingRoster = false;
    if (this.#network !== network) {
      stopStanding?.();
      return;
    }
    this.#unwatchStanding = stopStanding;

    const entryKey = hex(device.node);
    let reconnectReady = false;
    const syncEntryReconnect = (presentKeys: ReadonlySet<string>, initialFallback: boolean) => {
      if (!initialFallback && !presentKeys.has(entryKey)) {
        this.#stopReconnect?.();
        this.#stopReconnect = undefined;
        return;
      }
      if (
        reconnectReady &&
        !this.#stopReconnect &&
        device.url &&
        this.#network === network &&
        !pairing?.signal.aborted
      ) {
        this.#stopReconnect = reconnectEndpoint(
          transport,
          state.node(device.node),
          device.url,
          device.node,
        );
      }
    };

    const reconcileRoster = () => {
      if (this.#forgetting) return;
      let moved = false;
      this.#together(() => {
        if (this.#network !== network || this.#forgetting) return;
        const rawOwners = device.roster.owners().filter((entry) => !entry.conflict);
        const nowMs = Date.now();
        const entries: RosterOwnerEntry[] = rawOwners.map((entry) => {
          const admitted = device.roster.admitted(entry.noiseKey, nowMs);
          return {
            key: hex(entry.noiseKey),
            noiseKey: Uint8Array.from(entry.noiseKey),
            resourceId: hex(entry.nodeId),
            name: admitted?.name || entry.name || "Node",
            os: ownerOS(entry),
            relays: entry.relays ?? [],
          };
        });
        const initialFallback =
          entries.length === 0 &&
          !network.nodeKeys.length &&
          !this.snapshot.networkId &&
          !device.roster.owners().length;
        if (initialFallback) {
          const fallbackKey = Uint8Array.from(this.#selectedNode ?? device.node);
          entries.push({
            key: hex(fallbackKey),
            noiseKey: fallbackKey,
            resourceId: "",
            name: device.roster.admitted(fallbackKey, nowMs)?.name || "Node",
            os: "",
            relays: [],
          });
        }
        const previous = this.snapshot.topology;
        const prevActiveId = network.activeNodeId;
        const prevSnapshotNode = this.snapshot.nodeId;
        const presentKeys = new Set(entries.map((entry) => entry.key));
        const { activeChanged, removedKeys } = network.syncRoster(
          entries,
          preferredKey,
          device.roster.networkName() || "Network",
        );
        // Prune cached sessions for any node absent from the current roster,
        // including nodes removed while disconnected before this NetworkStore existed.
        this.#sessionCache.pruneNodes(networkId, presentKeys);
        if (!initialFallback) {
          this.sidebarSeen.pruneNodes(networkId, presentKeys);
          this.networkSettings.pruneNodes(presentKeys);
          this.#pairingCommands.pruneNodes(presentKeys);
          this.exits.pruneNodes(presentKeys);
          this.sharing.pruneNodes(presentKeys);
        }
        if (!initialFallback) {
          const present = (network: string, node: string) =>
            network === networkId && presentKeys.has(node);
          this.accountSwitches.prune(present);
          const removed = new Set(removedKeys);
          // A returning Node reads its own checkpoint when opening its outbox.
          for (const key of interrupted) {
            if (presentKeys.has(key)) this.#pendingRemovals.delete(key);
            else removed.add(key);
          }
          interrupted.length = 0;
          // On reconnect the new NetworkStore has never seen the departed Nodes.
          if (!prevActiveId && this.snapshot.ownKey === ownKey)
            for (const { id } of previous) if (!presentKeys.has(id)) removed.add(id);
          const queued = localSendsFor(this).prune(
            present,
            (network, node) => network === networkId && removed.has(node),
          );
          for (const key of removed) {
            const clearing = clearOutboxStorage(ownKey, key, {
              current,
              save: recoverRemoved,
              queued: queued.filter((row) => row.network === networkId && row.node === key),
            });
            this.#pendingRemovals.set(key, clearing);
            void clearing.then(() => {
              if (this.#pendingRemovals.get(key) === clearing) this.#pendingRemovals.delete(key);
            }, reportRemoval);
          }
        }
        syncEntryReconnect(presentKeys, initialFallback);
        // A fallback Node does not establish that other Nodes have left.
        if (!initialFallback && this.drafts instanceof NodeDrafts)
          this.drafts.prune(networkId, presentKeys);
        for (const key of this.#commandsByNode.keys()) {
          if (presentKeys.has(key)) continue;
          this.#commandsByNode.get(key)?.clearRecoveries();
          this.#commandsByNode.delete(key);
          this.projectSettings.forgetNode(key);
        }
        const goneWhileAway = !prevActiveId && prevSnapshotNode !== network.activeNodeId;
        if (
          (removedKeys.includes(prevActiveId) || (prevSnapshotNode && goneWhileAway)) &&
          this.snapshot.selected
        ) {
          this.#dropOpenSession();
        }
        this.machineSearch.sync(
          entries.map((entry) => entry.key),
          (key) => network.node(key)!.remote,
        );
        const active = network.activeNode();
        const sameNode = Boolean(active && prevSnapshotNode && active.key === prevSnapshotNode);
        const changed = activeChanged || (!active && !!prevSnapshotNode);
        if (changed) {
          this.#bindWriteGuard(active);
          this.#attachSubclients(active, device);
          moved = true;
        }
        const machines = this.#projectMachines(
          rawOwners.flatMap((entry) => {
            const admitted = device.roster.admitted(entry.noiseKey, nowMs);
            return admitted ? [{ node: hex(entry.nodeId), name: admitted.name }] : [];
          }),
        );
        this.#update({
          ...(changed
            ? sameNode
              ? this.#projectFullNode(active, true)
              : { ...this.#projectFullNode(active), ...this.#dropHours() }
            : {}),
          machines,
          networkId,
          networkName: network.networkName,
          ownKey,
          sidebarNodes: this.#projectSidebarNodes(),
          topology: this.#projectTopology(),
          connections: this.#projectConnections(),
          pairings: this.#projectPairings(),
          pairingCommands: this.#projectPairingCommands(),
        });
      });
      if (moved && this.#wantsUsage) this.watchUsage(true);
    };

    reconcileRoster();
    if (this.#network !== network) return;
    this.#left = undefined;
    this.#emitNetwork();
    if (this.#network !== network) return;

    const stopRoster = device.watchRoster(reconcileRoster);
    if (this.#network !== network || generation !== this.#generation) {
      stopRoster();
      return;
    }
    this.#unwatchRoster = stopRoster;
    const stopPeers = transport.watch((peers) => {
      if (this.#network !== network) return;
      const info: PeerLinkInfo[] = peers.map((peer) => ({
        key: hex(peer.key),
        rtt: peer.rtt,
        route:
          peer.via && "relay" in peer.via
            ? { kind: "relayed", relay: peer.via.relay }
            : peer.via && "carrier" in peer.via
              ? { kind: "forwarded", through: hex(peer.via.carrier) }
              : { kind: "direct" },
      }));
      network.updatePeers(info);
    });
    if (this.#network !== network || generation !== this.#generation) {
      stopPeers();
      return;
    }
    this.#unwatchPeers = stopPeers;

    this.#restoring = false;
    // A subscription refusal discovered on the way out still applies.
    const recovered = this.snapshot.error === this.#retryError;
    this.#retryError = undefined;
    this.#update({ phase: "paired", code: "", ...(recovered ? { error: "" } : {}) });

    reconnectReady = true;
    const currentOwners = device.roster.owners();
    syncEntryReconnect(
      new Set(currentOwners.filter((entry) => !entry.conflict).map((entry) => hex(entry.noiseKey))),
      currentOwners.length === 0,
    );
  }

  // wantWrites registers or clears a caller's interest in probing whether
  // this Node's settings may be written.
  wantWrites(source: string, wanted: boolean): void {
    if (wanted) this.#writeSources.add(source);
    else this.#writeSources.delete(source);
    this.#guard?.want(source, wanted);
  }

  // showSettings says whether a page of the Node's settings is on screen.
  showSettings(shown: boolean): void {
    this.wantWrites("settings", shown);
  }

  // writesFor says whether the given setting write operations (or all of them)
  // are allowed on the connected Node.
  writesFor(ops?: readonly string[]): Writes {
    return this.#guard ? this.#guard.status(ops) : (this.snapshot.writes ?? "checking");
  }

  get entryNodeKey() {
    return this.#device ? hex(this.#device.node) : this.snapshot.nodeId;
  }

  remoteForNode(networkId: string, nodeId: string): Remote | undefined {
    if (!networkId || networkId !== this.snapshot.networkId) return undefined;
    const entry = this.#network?.node(nodeId);
    if (!entry || entry.closed) return undefined;
    return entry.remote;
  }

  #pairingRemote(nodeId: string): Remote {
    const network = this.#network;
    const node = network && !network.closed ? network.node(nodeId) : undefined;
    if (!node || node.closed || !node.inRoster) {
      throw new Error("This Node is no longer in the Network.");
    }
    if (node.remote.state !== "connected") {
      throw new Error("The Node is disconnected.");
    }
    return node.remote;
  }

  async answerPairing(nodeId: string, id: string, allow: boolean): Promise<void> {
    const remote = this.#pairingRemote(nodeId);
    return this.#pairingCommands.decide(
      nodeId,
      id,
      allow,
      (signal) => new AppCommands(withSignal(remote, signal)).answerPairing(id, allow),
      remote,
      () => this.answerPairing(nodeId, id, allow),
    );
  }

  stopPairing(nodeId: string, id: string): void {
    this.#pairingCommands.stopWaiting(nodeId, id, "allow");
    this.#pairingCommands.stopWaiting(nodeId, id, "deny");
  }

  async checkPairing(nodeId: string, id: string): Promise<void> {
    return this.#pairingCommands.check(nodeId, id, this.#pairingRemote(nodeId));
  }

  abandonPairing(nodeId: string, id: string): void {
    this.#pairingCommands.abandon(nodeId, id);
  }

  async selectNode(key: string, sessionId?: string): Promise<void> {
    if (key === this.snapshot.nodeId) {
      if (sessionId !== undefined) {
        this.open(sessionId);
      }
      return;
    }
    if (this.#resuming || this.#forgetting)
      throw new Error("The Node selection is changing. Try again.");
    const change = this.#selectNode(key, sessionId);
    this.#changing = change.catch(() => {});
    return change;
  }

  async #selectNode(key: string, sessionId?: string): Promise<void> {
    const network = this.#network;
    if (!network || network.closed) {
      throw new Error("This Node is no longer in the Network.");
    }
    const target = network.node(key);
    if (!target || target.closed || !target.inRoster) {
      throw new Error("This Node is no longer in the Network.");
    }
    if (key === network.activeNodeId) {
      if (sessionId !== undefined) {
        this.open(sessionId);
      }
      return;
    }

    this.#together(() => {
      const hadSelected = Boolean(this.snapshot.selected);
      if (hadSelected) {
        this.#saveCurrentSession();
        this.#detachConversationHandles(false);
      }
      const next = network.selectNode(key);
      this.#selectedNode = Uint8Array.from(next.noiseKey);
      this.#bindWriteGuard(next);
      this.#attachSubclients(next, this.#device);
      this.#update({
        ...this.#projectFullNode(next),
        ...this.#dropHours(),
        ...(sessionId === undefined && hadSelected
          ? {
              selected: "",
              queued: undefined,
              queueEntries: undefined,
              queueStarting: undefined,
              sent: undefined,
              items: [],
              moreHistory: false,
              loadingHistory: false,
              historyLimited: false,
              scrollPosition: undefined,
            }
          : {}),
        error: "",
      });
      if (sessionId !== undefined) {
        this.#open(sessionId, false, true);
      }
    });
    // A draining subscription can still report connected with no path for new streams.
    if (!network.transport.peers?.().some((peer) => hex(peer.key) === key)) this.#redial(target);
    // After the switch is told: it reads whether the new Node is connected.
    if (this.#wantsUsage) this.watchUsage(true);
  }

  async forget(version?: number): Promise<void> {
    if (
      version !== undefined &&
      (this.#closed || this.#resuming || this.#settlingPairing || version !== this.#pairingVersion)
    )
      throw new Error("The saved pairing changed. Check the device list before trying again.");
    if (this.#forgetting) throw new Error("This Network is being forgotten.");
    this.#forgetting = true;
    this.#cancelRecovery();
    this.#sessionCache.clear();
    this.cancelPairing();
    const outboxes: Outbox[] = [];
    const knownNodes = new Set(this.#pendingRemovals.keys());
    const confirmedKey = this.snapshot.ownKey || this.#pendingIdentity.split("/")[2];
    let ownKey = this.#network?.ownKey || this.snapshot.ownKey;
    const collectKnown = () => {
      if (this.#network) {
        if (!ownKey && this.#network.ownKey) ownKey = this.#network.ownKey;
        for (const [key, node] of this.#network.nodes) {
          node.forbidOutbox();
          knownNodes.add(key);
          if (node.outbox && !outboxes.includes(node.outbox)) outboxes.push(node.outbox);
        }
      }
      if (this.#device) {
        if (!ownKey) ownKey = hex(this.#device.keypair.publicKey);
        if (this.#device.node) knownNodes.add(hex(this.#device.node));
        for (const entry of this.#device.roster.owners()) {
          knownNodes.add(hex(entry.noiseKey));
        }
      }
      if (this.snapshot.nodeId) knownNodes.add(this.snapshot.nodeId);
      // All there is to know the others by after a resume that failed.
      for (const { id } of this.snapshot.topology) knownNodes.add(id);
    };
    collectKnown();
    // Drop the settings before waiting for outstanding writes or storage.
    this.#attachSubclients(undefined, undefined);
    this.#update({ ...this.#dropHours(), ...this.#emptySettings() });
    try {
      // A connection being made would outlive the release, and one made anew
      // the deletion: nothing connected may write the pairing back.
      if (this.#pairingDone)
        await within(
          this.#pairingDone,
          "Pairing is still finishing. The Network was not forgotten. Try again shortly.",
        );
      if (this.#unconfirmedPairing)
        throw new Error("The saved pairing changed. The Network was not forgotten.");
      await this.#changing;
      collectKnown();
      if (this.#network) {
        const settled = await Promise.all(
          [...this.#network.nodes.values()].map((node) => node.settleOutbox()),
        );
        for (const box of settled) {
          if (box && !outboxes.includes(box)) outboxes.push(box);
        }
      }
      await this.#release();
      await within(
        Promise.all([this.drafts.settled(), ...outboxes.map((box) => box.drain())]),
        "Messages are still being stored. The Network was not forgotten. Try again shortly.",
      );
      const [primary, ...rest] = outboxes;
      await forgetPairing(
        { clear: () => this.store.clear(confirmedKey || ownKey) },
        primary,
        this.drafts,
      );
      this.#rememberPending("");
      await within(this.sidebarSeen.clear(), { ms: STORE_TIMEOUT_MS }).catch(() => {});
      for (const extra of rest) {
        await extra.clear().catch(() => {});
      }
      for (const box of outboxes) {
        await box.drain();
      }
      if (ownKey) await discardOutboxes(ownKey, knownNodes);
    } catch (cause) {
      this.#forgetting = false;
      if (this.snapshot.phase === "unpaired" || this.snapshot.phase === "restoring")
        this.#update({ error: String(cause) });
      if (!this.#suspended) void this.resume();
      throw cause;
    }
    this.#localStore = undefined;
    this.#forgetting = false;
    this.#restoring = false;
    this.#clearPairing();
  }

  #emptySettings(): Partial<Snapshot> {
    return {
      connected: false,
      networkName: "",
      nodeName: "",
      machines: [],
      relays: [],
      agents: [],
      providers: [],
      prices: undefined,
      limits: undefined,
      routers: undefined,
      routerSettings: undefined,
      childDefaults: undefined,
      projectDefaults: new Map(),
      devices: [],
      installations: new Map(),
      voice: undefined,
      usage: [],
      hours: undefined,
      offeredCommands: new Map(),
      writes: undefined,
      providerCommands: new Map(),
      providerCommandActions: new Map(),
      deviceCommands: new Map(),
      deviceCommandActions: new Map(),
      ownCommands: new Map(),
      voiceCommand: undefined,
    };
  }

  #clearPairing(override?: Partial<Snapshot>) {
    this.#pendingRemovals.clear();
    this.plugins.clearAll();
    this.#retryError = undefined;
    this.#dropLocalState();
    this.#attachSubclients(undefined, undefined);
    this.#lastHours = undefined;
    this.#decodeError = undefined;
    this.#keptSidebarNodes.clear();
    this.#sidebarCache.clear();
    this.#sessionCache.clear();
    this.#stopLogErrorWatch();
    this.starts.clear();
    this.#selectedNode = undefined;
    this.#resumeSelected = "";
    this.#turnsSynced = false;
    this.#currentScrollPosition = undefined;
    this.#transcript.reset();
    this.#dropConversation();
    if (this.#left) {
      this.#left = undefined;
      this.#emitNetwork();
    }
    this.#update({
      phase: "unpaired",
      code: "",
      connected: false,
      sidebarNodes: [],
      sessions: [],
      agents: [],
      providers: [],
      offeredCommands: new Map(),
      usage: [],
      hours: undefined,
      hoursStatus: "idle",
      hoursError: "",
      hoursFailed: 0,
      hoursSyncing: false,
      prices: undefined,
      childDefaults: undefined,
      projectDefaults: new Map(),
      turnRecords: [],
      turnsReady: true,
      replyHistoryReady: false,
      itemOffsets: new Map(),
      transcriptEpoch: new Uint8Array(),
      transcriptBase: 0n,
      projects: [],
      devices: [],
      sessionCommands: new Map(),
      sessionCommandActions: new Map(),
      deviceCommands: new Map(),
      deviceCommandActions: new Map(),
      ownCommands: new Map(),
      providerCommands: new Map(),
      providerCommandActions: new Map(),
      voice: undefined,
      voiceCommand: undefined,
      nodeId: "",
      nodeResourceId: "",
      machines: [],
      networkId: "",
      sessionsReady: false,
      nodeName: "",
      nodeOS: "",
      route: undefined,
      rtt: undefined,
      routers: undefined,
      limits: undefined,
      routerSettings: undefined,
      writes: undefined,
      relays: [],
      topology: [],
      connections: new Map(),
      pairings: [],
      pairingCommands: new Map(),
      installations: new Map(),
      networkName: "",
      ownKey: "",
      requests: [],
      selected: "",
      queued: undefined,
      queueEntries: undefined,
      queueStarting: undefined,
      sent: undefined,
      items: [],
      unsent: [],
      moreHistory: false,
      loadingHistory: false,
      historyLimited: false,
      scrollPosition: undefined,
      error: "",
      ...override,
    });
  }

  cancelPairing() {
    this.#lookup++;
    // Forget needs the bounded read to verify the already confirmed device.
    if (!this.#forgetting || !this.#pairing) this.#identityRead?.abort();
    this.#pairing?.abort();
  }

  /**
   * Locks the target Node at write entry so mid-flight Node switches never
   * redirect commands, uploads, approvals, or state writebacks to another Node.
   */
  #lockNode(originNode?: string, requireConnected = true): LockedNode {
    if (this.#closed || this.#forgetting) throw new Error("The Node is disconnected.");
    const network = this.#network;
    const node = originNode !== undefined ? network?.node(originNode) : network?.activeNode();
    if (!node || node.closed || !node.inRoster) {
      throw new Error("The Node is disconnected.");
    }
    if (requireConnected) {
      const isFocused = node.key === network?.activeNodeId;
      const connected =
        (node.connection.connected || (isFocused && this.snapshot.connected)) &&
        node.remote.state !== "closed";
      if (!connected) throw new Error("The Node is disconnected.");
    }
    return {
      node,
      key: node.key,
      remote: node.remote,
      generation: node.generation,
    };
  }

  async rewindForEdit(
    item: string,
    originNode?: string,
    originSession?: string,
    signal?: AbortSignal,
  ): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review and send again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review and send again.");
    const locked = this.#lockNode(originNode);
    const sessionId = originSession ?? this.snapshot.selected;
    const point = editablePoints(this.snapshot).get(item);
    if (!point) throw new Error("This message can no longer be edited. Refresh the conversation.");
    return this.#commands(locked.key).session.run(
      locked.key,
      sessionId,
      "rewind",
      (sig) =>
        new AppCommands(withSignal(locked.remote, sig)).rewind(sessionId, point.at, point.turn),
      { remote: locked.remote, signal },
    );
  }

  async dismissTurn(
    turn: string,
    originNode?: string,
    originSession?: string,
    signal?: AbortSignal,
    expectedLastTurn = "",
  ): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review and try again.");
    const locked = this.#lockNode(originNode);
    const sessionId = originSession ?? this.snapshot.selected;
    if (!sessionId) throw new Error("No conversation is selected.");
    return this.#commands(locked.key).session.run(
      locked.key,
      sessionId,
      "dismiss",
      (sig) =>
        new AppCommands(withSignal(locked.remote, sig)).dismissTurn(
          sessionId,
          turn,
          expectedLastTurn,
        ),
      { remote: locked.remote, signal },
    );
  }

  async deleteFailedTurn(
    target: FailedDeleteTarget,
    originNode?: string,
    originSession?: string,
    signal?: AbortSignal,
  ): Promise<void> {
    if (target.kind === "dismiss") {
      return this.dismissTurn(
        target.turn,
        originNode,
        originSession,
        signal,
        target.expectedLastTurn ?? "",
      );
    }
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review and try again.");
    const locked = this.#lockNode(originNode);
    const sessionId = originSession ?? this.snapshot.selected;
    if (!sessionId) throw new Error("No conversation is selected.");
    return this.#commands(locked.key).session.run(
      locked.key,
      sessionId,
      "rewind",
      (sig) =>
        new AppCommands(withSignal(locked.remote, sig)).rewind(
          sessionId,
          target.at,
          target.turn,
          target.expectedLastTurn,
        ),
      { remote: locked.remote, signal },
    );
  }

  async fork(at: string, originNode?: string): Promise<string> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Open the conversation again to fork.");
    const locked = this.#lockNode(originNode);
    const sessionId = this.snapshot.selected;
    const session = locked.node.sessions.get(sessionId);
    const agent = session ? locked.node.activeCollections?.agents.get(session.agent) : undefined;
    if (
      !session ||
      !agent?.fork ||
      !this.snapshot.itemOffsets.has(at) ||
      !this.snapshot.items.some((i) => i.id === at && i.kind.case === "agent")
    )
      throw new Error("Choose a recorded agent message to fork from.");
    return this.#commands(locked.key).forks.fork(locked.key, session.id, at, {
      permission: session.permission,
      provider: session.provider,
      model: session.model,
      effort: session.effort,
    });
  }

  async renameSession(id: string, typed: string, originNode?: string): Promise<void> {
    const title = typed.trim();
    if (!fitsTitle(title))
      throw new Error("Enter a non-empty title within the Node's title limit.");
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Open the conversation again to rename.");
    const locked = this.#lockNode(originNode);
    return this.#commands(locked.key).session.run(
      locked.key,
      id,
      "rename",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).rename(id, title),
      { remote: locked.remote },
    );
  }

  async archiveSession(id: string): Promise<void> {
    const syncMessage = "Conversations are still syncing. Try archiving again in a moment.";
    const active = this.#activeNode;
    let locked: LockedNode | undefined;
    let sessions: Session[];
    if (active) {
      locked = this.#lockNode();
      const sessionsStore = locked.node.sessions;
      const network = this.#network!;
      let unwatchSwitch: (() => void) | undefined;
      try {
        await new Promise<void>((resolve, reject) => {
          let done = false;
          const finish = (err?: unknown) => {
            if (done) return;
            done = true;
            unwatchSwitch?.();
            if (err) reject(err);
            else resolve();
          };
          unwatchSwitch = network.watchActiveNode((next) => {
            if (next?.key !== locked!.key) finish(new Error(syncMessage));
          });
          sessionsStore.settled().then(
            () => finish(),
            (err) => finish(err),
          );
        });
      } catch {
        throw new Error(syncMessage);
      }
      if (
        this.#closed ||
        locked.node.closed ||
        locked.node.generation !== locked.generation ||
        this.#network !== network ||
        network.activeNodeId !== locked.key ||
        !locked.node.connection.connected ||
        !sessionsStore.synced
      )
        throw new Error(syncMessage);
      sessions = sessionsStore.list;
    } else {
      if (!this.snapshot.sessionsReady) throw new Error(syncMessage);
      sessions = this.snapshot.sessions;
    }
    if (!archivable(sessions.find((session) => session.id === id)))
      throw new Error("Only an idle conversation can be archived.");
    // On Nodes before 0.2.105 (which lack session.archiveLeaf and ignore
    // cascade=false), checking listed descendants prevents silently archiving
    // known idle children. A child just created on the Node that has not yet
    // been pushed to the client cannot be blocked client-side; that is a
    // 0.2.104 server limitation.
    if (hasListedDescendants(sessions, id))
      throw new Error("Archive this conversation's child conversations first.");
    const current = this.#lockNode();
    if (locked && (current.key !== locked.key || current.remote !== locked.remote))
      throw new Error(syncMessage);
    return this.#commands(current.key).session.run(
      current.key,
      id,
      "archive",
      (sig) => new AppCommands(withSignal(current.remote, sig)).archive(id),
      { remote: current.remote },
    );
  }

  async unarchiveSession(id: string, originNode?: string): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Open Archive again to restore.");
    const locked = this.#lockNode(originNode);
    return this.#commands(locked.key).session.run(
      locked.key,
      id,
      "unarchive",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).unarchive(id),
      { remote: locked.remote },
    );
  }

  async checkSessionCommand(id: string, operation?: SessionOperation): Promise<void> {
    const locked = this.#lockNode();
    await this.#commands(locked.key).session.check(locked.key, id, locked.remote, operation);
  }

  abandonSessionCommand(id: string, operation?: SessionOperation): boolean {
    const node = this.snapshot.nodeId;
    return node ? this.#commands(node).session.abandon(node, id, operation) : false;
  }

  async compact(id = this.snapshot.selected, originNode?: string): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Open the conversation again to compact.");
    const locked = this.#lockNode(originNode);
    if (!id) throw new Error("Open a conversation first.");
    // Compact is a slow operation: never cut it off with a short timeout.
    return this.#commands(locked.key).session.run(
      locked.key,
      id,
      "compact",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).compact(id),
      { remote: locked.remote, timeoutMs: 300_000 },
    );
  }

  async unqueue(
    id: bigint,
    run = false,
    originNode?: string,
    originSession?: string,
  ): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review the queue and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review the queue and try again.");
    const locked = this.#lockNode(originNode);
    const session = originSession ?? this.snapshot.selected;
    return this.#commands(locked.key).session.run(
      locked.key,
      session,
      "unqueue",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).unqueue(session, id, run),
      { remote: locked.remote },
    );
  }

  async editQueued(
    id: bigint,
    text: string,
    originNode?: string,
    originSession?: string,
  ): Promise<void> {
    if (this.snapshot.queueEntries?.some((entry) => entry.id === id && !canEditQueued(entry)))
      throw new Error("This queued message cannot be edited.");
    if (new TextEncoder().encode(text).length > 64 * 1024)
      throw new Error("Write a message of at most 64 KiB.");
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review the queue and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review the queue and try again.");
    const locked = this.#lockNode(originNode);
    const session = originSession ?? this.snapshot.selected;
    if (!session) throw new Error("Open a conversation first.");
    return this.#commands(locked.key).session.run(
      locked.key,
      session,
      "edit-queued",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).editQueued(session, id, text),
      { remote: locked.remote },
    );
  }

  async reorderQueue(ids: bigint[], originNode?: string, originSession?: string): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review the queue and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review the queue and try again.");
    const locked = this.#lockNode(originNode);
    const session = originSession ?? this.snapshot.selected;
    if (!session) throw new Error("Open a conversation first.");
    return this.#commands(locked.key).session.run(
      locked.key,
      session,
      "reorder",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).reorderQueue(session, ids),
      { remote: locked.remote },
    );
  }

  /** The folders in path on the Node, or in its home directory if empty. */
  async listFolders(
    path: string,
    hidden: boolean,
    originNode: string,
    signal?: AbortSignal,
  ): Promise<Directories> {
    const remote = this.#lockNode(originNode).remote;
    return readWithin((sig) => listDirectories(withSignal(remote, sig), path, hidden), {
      ms: READ_TIMEOUT_MS,
      signal,
    });
  }

  // addProject adds a project and resolves to the path the Node keeps it
  // under: its real one, where it was typed through a link or with "~".
  async addProject(path: string, originNode?: string): Promise<string> {
    if (!path || path.includes("\0") || new TextEncoder().encode(path).length > 4096)
      throw new Error("Enter a project path of at most 4096 bytes.");
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review and add the project again.");
    const locked = this.#lockNode(originNode);
    const outcome = await commandWithin(
      (sig) => new AppCommands(withSignal(locked.remote, sig)).addProject(path),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted) throw new Error(outcome.message);
    return readWithin((sig) => listDirectories(withSignal(locked.remote, sig), path), {
      ms: READ_TIMEOUT_MS,
    }).then(
      (dir) => dir.path || path,
      () => path,
    );
  }

  async renameDevice(key: string, typed: string): Promise<void> {
    const name = deviceName(typed);
    if (!name) throw new Error("Device names must be 1–64 bytes without control characters.");
    const locked = this.#lockNode();
    return this.#commands(locked.key).device.run(
      locked.key,
      key,
      "rename",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).renameDevice(key, name),
      { remote: locked.remote, retry: () => this.renameDevice(key, name) },
    );
  }
  async keepDevice(key: string): Promise<void> {
    const locked = this.#lockNode();
    return this.#commands(locked.key).device.run(
      locked.key,
      key,
      "keep",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).keepDevice(key),
      { remote: locked.remote, retry: () => this.keepDevice(key) },
    );
  }
  async revokeDevice(key: string): Promise<void> {
    const locked = this.#lockNode();
    return this.#commands(locked.key).device.run(
      locked.key,
      key,
      "revoke",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).revokeDevice(key),
      { remote: locked.remote, retry: () => this.revokeDevice(key) },
    );
  }
  async checkDeviceCommand(key: string, operation?: DeviceOperation): Promise<void> {
    const locked = this.#lockNode();
    await this.#commands(locked.key).device.check(locked.key, key, locked.remote, operation);
  }
  stopRevoke(key: string) {
    this.#commands(this.snapshot.nodeId).device.stopWaiting(this.snapshot.nodeId, key, "revoke");
  }
  abandonDeviceCommand(key: string, operation?: DeviceOperation): boolean {
    const node = this.snapshot.nodeId;
    return node ? this.#commands(node).device.abandon(node, key, operation) : false;
  }

  async saveDefaults(next: ChildDefaultsInit, path?: string): Promise<void> {
    const locked = this.#lockNode();
    const outcome = await commandWithin(
      (sig) => {
        const remote = withSignal(locked.remote, sig);
        return path === undefined
          ? saveChildDefaults(remote, next)
          : setProjectChildDefaults(remote, path, next);
      },
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted) throw new Error(outcome.message);
  }
  async setPriceSource(source: string): Promise<void> {
    if (source !== "catalog" && source !== "models.dev")
      throw new Error("Choose a supported price source.");
    const locked = this.#lockNode();
    const outcome = await commandWithin(
      (sig) => new AppCommands(withSignal(locked.remote, sig)).setPriceSource(source),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted) throw new Error(outcome.message);
  }

  async acceptShare(opening: OpenSharedInvite, signal: AbortSignal): Promise<string> {
    const locked = this.#lockNode();
    const device = this.#device;
    await guardWrites(locked.remote).preflight(
      nameOf(API.shareJoin),
      opening.preflightPayload(),
      signal,
    );
    if (!device || device !== this.#device) throw new Error("Pair with a Node first.");
    return opening.open(device, locked.remote, signal);
  }

  async guest(shared: Shared): Promise<NativeGuest> {
    if (this.#guest?.id === hex(shared.id)) return this.#guest;
    if (
      this.#guest &&
      [...this.#guest.state.values()].some(
        (command) => command.phase === "pending" || command.phase === "uncertain",
      )
    )
      throw new Error(
        "Check the current guest conversation's pending command before switching shares.",
      );
    // Reopening storage here could rebind the main connection's next
    // roster write or deletion to a different identity.
    const device = this.#device;
    if (!device) throw new Error("Pair with a Node first.");
    this.#guest?.close();
    this.#guest = new NativeGuest(shared, device);
    return this.#guest;
  }

  #lockProvider() {
    const locked = this.#lockNode();
    locked.node.checkAccess();
    if (locked.node.activeCollections?.providers.closed)
      throw new Error("Provider access has ended.");
    return locked;
  }

  async signInProvider(id: string) {
    const locked = this.#lockProvider();
    const provider = this.snapshot.providers.find((entry) => entry.id === id);
    if (
      !provider?.agent ||
      !this.snapshot.agents.some((agent) => agent.id === provider.agent && agent.agentAccounts)
    )
      throw new Error("Local account sign-in is unavailable on this Node.");
    return signInProvider(locked.remote, id);
  }

  async saveProvider(input: Parameters<AppCommands["saveProvider"]>[0]): Promise<void> {
    if (input.movedFrom || input.moveSource)
      throw new Error("Provider moves between Nodes are not available yet.");
    const locked = this.#lockProvider();
    const saved = {
      ...input,
      dialects: [...input.dialects],
      models: Object.fromEntries(
        Object.entries(input.models).map(([dialect, ids]) => [dialect, [...ids]]),
      ),
      target: input.target ? clone(ProviderTargetSchema, input.target) : undefined,
    };
    await this.#commands(locked.key).provider.run(
      locked.key,
      saved.id,
      "save",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).saveProvider(saved),
      {
        remote: locked.remote,
        retry: () => this.saveProvider(saved),
        safeError: saved.secret ? "The Node did not confirm the provider save." : undefined,
      },
    );
  }

  async deleteProvider(
    id: string,
    expected: Pick<Provider, "updatedMs" | "keyVersion">,
  ): Promise<void> {
    const locked = this.#lockProvider();
    const version = { updatedMs: expected.updatedMs, keyVersion: expected.keyVersion };
    await this.#commands(locked.key).provider.run(
      locked.key,
      id,
      "delete",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).deleteProvider(id, version),
      { remote: locked.remote, retry: () => this.deleteProvider(id, version) },
    );
  }

  async setOwnConfiguration(agent: string, off: boolean): Promise<void> {
    const locked = this.#lockNode();
    await this.#commands(locked.key).own.run(
      locked.key,
      agent,
      "configure",
      (sig) => new AppCommands(withSignal(locked.remote, sig)).setOwnConfiguration(agent, off),
      { remote: locked.remote },
    );
  }

  async checkOwnConfiguration(agent: string): Promise<void> {
    const locked = this.#lockNode();
    await this.#commands(locked.key).own.check(locked.key, agent, locked.remote);
  }

  abandonOwnConfiguration(agent: string): boolean {
    const node = this.snapshot.nodeId;
    return node ? this.#commands(node).own.abandon(node, agent) : false;
  }

  async checkProviderCommand(id: string, operation?: "save" | "delete"): Promise<void> {
    const locked = this.#lockNode();
    await this.#commands(locked.key).provider.check(locked.key, id, locked.remote, operation);
  }

  abandonProviderCommand(id: string, operation?: "save" | "delete"): boolean {
    const node = this.snapshot.nodeId;
    return node ? this.#commands(node).provider.abandon(node, id, operation) : false;
  }

  watchUsage(active: boolean) {
    this.#wantsUsage = active;
    if (!active) {
      this.#hours?.checkAccess();
      this.#hours?.close();
      this.#hours = undefined;
      this.#hoursProgressivePublished = false;
      if (
        this.snapshot.hours !== undefined ||
        this.snapshot.hoursStatus !== "idle" ||
        this.snapshot.hoursError !== "" ||
        this.snapshot.hoursFailed !== 0 ||
        this.snapshot.hoursSyncing
      ) {
        this.#update({
          hours: undefined,
          hoursStatus: "idle",
          hoursError: "",
          hoursFailed: 0,
          hoursSyncing: false,
        });
      }
      return;
    }
    if (this.#forgetting) return;
    if (this.snapshot.hours === undefined && this.#lastHours) {
      this.#update({
        hours: this.#lastHours,
        hoursStatus: "ready",
        hoursSyncing: this.snapshot.connected,
      });
    }
    if (!this.#remote) {
      if (
        this.snapshot.hoursStatus !== "error" ||
        this.snapshot.hoursError !== "The Node is disconnected." ||
        this.snapshot.hoursSyncing
      ) {
        this.#update({
          hoursStatus: this.snapshot.hours !== undefined ? "ready" : "error",
          hoursError: "The Node is disconnected.",
          hoursSyncing: false,
        });
      }
      return;
    }
    if (this.#hours) {
      if (!this.snapshot.connected && this.snapshot.hours === undefined) {
        if (
          this.snapshot.hoursStatus !== "error" ||
          this.snapshot.hoursError !== "The Node is disconnected."
        ) {
          this.#update({
            hoursStatus: "error",
            hoursError: "The Node is disconnected.",
            hoursSyncing: false,
          });
        }
      }
      return;
    }
    this.#hoursProgressivePublished = false;
    const connected = this.snapshot.connected;
    this.#update({
      hoursStatus: connected
        ? this.snapshot.hours !== undefined
          ? "ready"
          : "loading"
        : this.snapshot.hours !== undefined
          ? "ready"
          : "error",
      hoursError: connected ? "" : "The Node is disconnected.",
      hoursFailed: 0,
      hoursSyncing: connected,
    });
    this.#hours = this.#decoding.follow(
      this.#remote,
      USAGE_HOURS,
      decodeHourUsage,
      (rows) => this.#onHours(rows),
      { progressive: true },
    );
  }

  // #dropHours leaves the hours of the Node before, so none show under another.
  #dropHours(): Partial<Snapshot> {
    this.#lastHours = undefined;
    this.#hours?.close();
    this.#hours = undefined;
    this.#hoursProgressivePublished = false;
    return {
      hours: undefined,
      hoursStatus: this.#wantsUsage ? "loading" : "idle",
      hoursError: "",
      hoursFailed: 0,
      hoursSyncing: false,
    };
  }

  // #usageConnection is what the usage page says as its Node comes and goes.
  #usageConnection(connected: boolean): Partial<Snapshot> {
    if (!this.#wantsUsage) return {};
    if (!connected)
      return {
        hoursError: "The Node is disconnected.",
        hoursSyncing: false,
        ...(this.snapshot.hours === undefined ? { hoursStatus: "error" as const } : {}),
      };
    if (this.#hours?.error) return {};
    if (this.snapshot.hoursStatus !== "error") return { hoursError: "" };
    return {
      hoursError: "",
      hoursStatus: this.snapshot.hours !== undefined ? "ready" : "loading",
      hoursSyncing: this.#hours ? !this.#hours.synced : true,
    };
  }

  retryUsage() {
    this.#hours?.checkAccess();
    this.#hours?.close();
    this.#hours = undefined;
    this.#hoursProgressivePublished = false;
    this.#update({
      hoursStatus: this.snapshot.hours ? "ready" : "loading",
      hoursError: "",
      hoursFailed: 0,
      hoursSyncing: false,
    });
    if (this.#wantsUsage) this.watchUsage(true);
  }

  #onHours(rows: DecodedRows<HourUsage>) {
    if (rows !== this.#hours) return;
    if (rows.error) {
      const denied = accessLost(rows.error);
      if (denied) {
        this.#lastHours = undefined;
        rows.close();
        this.#hours = undefined;
      }
      this.#update({
        ...(denied ? { hours: undefined } : {}),
        hoursStatus: "error",
        hoursError: rows.error.message || String(rows.error),
        hoursFailed: rows.failed.size,
        hoursSyncing: false,
      });
      return;
    }
    if (rows.synced) {
      this.#hoursProgressivePublished = false;
      if (rows.entries.size === 0 && rows.failed.size > 0) {
        this.#lastHours = undefined;
        this.#update({
          hours: undefined,
          hoursStatus: "error",
          hoursError: "Could not decode usage records.",
          hoursFailed: rows.failed.size,
          hoursSyncing: false,
        });
        return;
      }
      this.#lastHours = rows.list;
      this.#update({
        hours: rows.list,
        hoursStatus: "ready",
        hoursError: "",
        hoursFailed: rows.failed.size,
        hoursSyncing: false,
      });
      return;
    }
    // Never wipe already-shown data back to loading during resync; avoid per-batch rows.list copies.
    if (this.snapshot.hours !== undefined) {
      if (!this.snapshot.hoursSyncing || this.snapshot.hoursFailed !== rows.failed.size) {
        this.#update({ hoursSyncing: true, hoursFailed: rows.failed.size });
      }
      return;
    }
    if (rows.entries.size > 0 && !this.#hoursProgressivePublished) {
      this.#hoursProgressivePublished = true;
      this.#update({
        hours: rows.list,
        hoursStatus: "ready",
        hoursError: "",
        hoursFailed: rows.failed.size,
        hoursSyncing: true,
      });
    }
  }

  async setVoice(voice?: VoiceSetting) {
    const locked = this.#lockNode();
    await this.#commands(locked.key).voice.run(
      locked.key,
      "voice",
      voice ? "save" : "remove",
      (sig) => {
        const remote = withSignal(locked.remote, sig);
        return voice ? saveVoice(remote, voice) : removeVoice(remote);
      },
      { remote: locked.remote },
    );
  }
  async checkVoiceCommand() {
    const locked = this.#lockNode();
    await this.#commands(locked.key).voice.check(locked.key, "voice", locked.remote);
  }
  abandonVoiceCommand(): boolean {
    const node = this.snapshot.nodeId;
    return node ? this.#commands(node).voice.abandon(node, "voice") : false;
  }
  dictate(language = "") {
    return openDictation(this.#lockNode().remote, language);
  }

  findFiles(text: string, cwd?: string, signal?: AbortSignal) {
    if (text.length > 256) throw new Error("File search is limited to 256 characters.");
    const locked = this.#lockNode();
    const where = cwd === undefined ? { sessionId: this.snapshot.selected } : { cwd };
    return readWithin((sig) => findFiles(withSignal(locked.remote, sig), where, text, 30), {
      ms: READ_TIMEOUT_MS,
      signal,
    });
  }

  // Async, so that with no connection it fails as any answer does: the page
  // that asks as it opens is not taken down.
  async providerCatalog(dialects: string[], signal?: AbortSignal) {
    const remote = this.#lockNode().remote;
    return readWithin((sig) => listProviderCatalog(withSignal(remote, sig), dialects), {
      ms: READ_TIMEOUT_MS,
      signal,
    });
  }
  async providerAdminUI(
    signal?: AbortSignal,
  ): Promise<{ available: boolean; pluginId: string; url: string; canOpen: boolean }> {
    const locked = this.#lockNode();
    const origin = this.#nodeOrigin;
    const nodeKey = locked.node.key;
    if (this.writesFor(["provider.adminUI"]) !== "allowed") {
      return { available: false, pluginId: "", url: "", canOpen: false };
    }
    const res = await readWithin((sig) => getProviderAdminUI(withSignal(locked.remote, sig)), {
      ms: READ_TIMEOUT_MS,
      signal,
    });
    if (this.#network?.activeNodeId !== nodeKey || this.#closed || this.#forgetting) {
      throw new Error("The Node changed.");
    }
    if (!res.available || !res.entryPath) {
      return { available: false, pluginId: "", url: "", canOpen: false };
    }
    const url = origin ? new URL(res.entryPath, origin).toString() : "";
    return { available: true, pluginId: res.pluginId, url, canOpen: url !== "" };
  }
  providerModels(ask: Parameters<typeof listProviderModels>[1], signal?: AbortSignal) {
    const remote = this.#lockNode().remote;
    return readWithin((sig) => listProviderModels(withSignal(remote, sig), ask), {
      ms: READ_TIMEOUT_MS,
      signal,
    });
  }
  resolveProvider(target: ProviderTarget, dialects: string[], signal?: AbortSignal) {
    const remote = this.#lockNode().remote;
    return readWithin((sig) => resolveProvider(withSignal(remote, sig), target, dialects), {
      ms: READ_TIMEOUT_MS,
      signal,
    });
  }

  async setModel(choice: { provider: string; model: string; effort: string }): Promise<void> {
    const locked = this.#lockNode();
    const id = this.snapshot.selected;
    if (!id) throw new Error("Open a conversation first.");
    const outcome = await commandWithin(
      (sig) => new AppCommands(withSignal(locked.remote, sig)).setModel(id, choice),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted)
      throw new Error(outcome.message || "The Node rejected the model change.");
  }

  async setRouter(router: string): Promise<void> {
    const locked = this.#lockNode();
    const id = this.snapshot.selected;
    const outcome = await commandWithin(
      (sig) => setRouter(withSignal(locked.remote, sig), id, router),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted) throw new Error(outcome.message);
  }

  async setPermission(level: string): Promise<void> {
    const locked = this.#lockNode();
    const session = locked.node.sessions.get(this.snapshot.selected);
    const agent = session ? locked.node.activeCollections?.agents.get(session.agent) : undefined;
    if (!session || !agent?.permissions.some((p) => p.id === level))
      throw new Error("Choose a permission level offered by this agent.");
    const outcome = await commandWithin(
      (sig) =>
        new AppCommands(withSignal(locked.remote, sig)).setPermission(
          session.id,
          level,
          session.permissionRevision,
        ),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted)
      throw new Error(outcome.message || "The Node rejected the permission change.");
  }

  async create(
    project = "",
    agentId = this.snapshot.agents[0]?.id,
    settings: Parameters<AppCommands["createSession"]>[4] = {},
  ): Promise<void> {
    const locked = this.#lockNode(undefined, false);
    const agent = locked.node.activeCollections?.agents.list.find(
      (candidate) => candidate.id === agentId,
    );
    if (!agent) throw new Error("No agent is available on this Node.");
    if (ownModelUnavailable(agent, settings.provider ?? ""))
      throw new Error("Choose another model before starting a conversation.");
    const id = await this.creation.create(project, agent.id, settings);
    if (!this.#closed && this.#activeNode?.key === locked.key) {
      this.open(id);
    }
  }

  #stopLogErrorWatch() {
    if (this.#logErrorTimer === undefined) return;
    clearInterval(this.#logErrorTimer);
    this.#logErrorTimer = undefined;
  }

  // Sample once for the view and again at dispatch, since a turn may still
  // be decoding between notifications. A settled empty mirror is valid.
  get replyHistoryReady(): boolean {
    const s = this.snapshot;
    if (!s.selected || s.sessionInvalidated) return false;
    if (!s.connected) return s.replyHistoryReady;
    const turns = this.#turns;
    const latest = this.#activeNode?.sessions.get(s.selected)?.turns;
    return Boolean(
      !this.#handoff.syncing &&
        s.turnsReady &&
        turns?.isSettled() &&
        !turns.failed.size &&
        turns.mirror.live !== false &&
        this.#queue?.synced &&
        this.#queue.live !== false &&
        !this.#queue.error &&
        !this.#currentSubscriptionError() &&
        (!latest || turns.entries.has(turnId(latest))) &&
        s.sent?.every((r) => !r.turn || turns.entries.has(r.turn)),
    );
  }

  #currentSubscriptionError(): unknown {
    const queueError = this.#queue?.error;
    return (
      this.#log?.error ??
      this.#turns?.error ??
      (accessLost(queueError) ? queueError : this.#stopLive?.accessError())
    );
  }

  #detachConversationHandles(keepMedia = false) {
    const retainMedia = keepMedia && !this.#currentSubscriptionError();
    this.#openSeq++;
    this.#resumeSelected = "";
    this.#stopLogErrorWatch();
    this.#log?.close();
    this.#log = undefined;
    this.#stopLive?.();
    this.#stopLive = undefined;
    this.#queue?.close();
    this.#queue = undefined;
    this.#turns?.close();
    this.#turns = undefined;
    this.#download?.close();
    this.#download = undefined;
    this.#downloadNodeKey = "";
    this.#media?.close(retainMedia);
    this.#media = undefined;
    this.#mediaGeneration++;
    this.#handoff.clear();
  }

  #saveCurrentSession() {
    localSendsFor(this).leaving(this.snapshot);
    const sessionId = this.snapshot.selected;
    const networkId = this.snapshot.networkId;
    const nodeKey = this.snapshot.nodeId;
    if (!sessionId || !networkId || !nodeKey) return;
    const nodeRemoved = Boolean(this.#network && !this.#network.node(nodeKey)?.inRoster);
    const sessionRemoved = Boolean(
      this.#activeNode?.key === nodeKey &&
        this.#activeNode.sessions.synced &&
        !this.#activeNode.sessions.get(sessionId),
    );
    if (this.#currentSubscriptionError() || nodeRemoved || sessionRemoved) {
      this.#sessionCache.delete(networkId, nodeKey, sessionId);
      this.#media?.close(false);
      this.#media = undefined;
      this.#mediaGeneration++;
      this.#transcript = new Transcript();
      this.#turnRecords = [];
      this.#turnsSynced = false;
      this.#liveItems = [];
      this.#currentScrollPosition = undefined;
      return;
    }
    const hasContent =
      this.#transcript.length > 0 ||
      this.#transcript.epoch.length > 0 ||
      this.#turnRecords.length > 0 ||
      this.#liveItems.length > 0 ||
      !!this.snapshot.queueStarting ||
      (this.snapshot.queueEntries?.length ?? 0) > 0 ||
      (this.snapshot.sent?.length ?? 0) > 0;
    if (!hasContent) return;
    this.#transcript.cancelLoad();
    const media = this.#media;
    if (media) {
      media.close(true);
      this.#media = undefined;
      this.#mediaGeneration++;
    }
    this.#sessionCache.put({
      networkId,
      nodeKey,
      sessionId,
      transcript: this.#transcript,
      turnRecords: this.#turnRecords,
      turnsSynced: this.#turnsSynced || Boolean(this.#turns?.synced),
      liveItems: this.#liveItems,
      media,
      queued: this.snapshot.queued,
      queueEntries: this.snapshot.queueEntries,
      queueStarting: this.snapshot.queueStarting,
      sent: this.snapshot.sent,
      scrollPosition: this.#currentScrollPosition,
    });
    // Detach parked transcript and arrays so the next session never mutates them.
    this.#transcript = new Transcript();
    this.#turnRecords = [];
    this.#turnsSynced = false;
    this.#liveItems = [];
    this.#currentScrollPosition = undefined;
  }

  #dropOpenSession() {
    const networkId = this.snapshot.networkId;
    const nodeKey = this.snapshot.nodeId;
    const sessionId = this.snapshot.selected;
    if (networkId && nodeKey && sessionId) {
      this.#sessionCache.delete(networkId, nodeKey, sessionId);
    }
    this.#detachConversationHandles(false);
    this.#transcript = new Transcript();
    this.#turnRecords = [];
    this.#turnsSynced = false;
    this.#liveItems = [];
    this.#currentScrollPosition = undefined;
    this.#update({
      selected: "",
      queued: undefined,
      queueEntries: undefined,
      queueStarting: undefined,
      sent: undefined,
      items: [],
      moreHistory: false,
      loadingHistory: false,
      historyLimited: false,
      scrollPosition: undefined,
      error: "",
    });
  }

  #invalidateOpenSession(message: string) {
    const networkId = this.snapshot.networkId;
    const nodeKey = this.#gathered?.nodeId ?? this.snapshot.nodeId;
    const sessionId = this.#gathered?.selected ?? this.snapshot.selected;
    if (networkId && nodeKey && sessionId) {
      this.#sessionCache.delete(networkId, nodeKey, sessionId);
    }
    this.#detachConversationHandles(false);
    this.#transcript = new Transcript();
    this.#turnRecords = [];
    this.#turnsSynced = false;
    this.#liveItems = [];
    this.#currentScrollPosition = undefined;
    this.#update({
      sessionInvalidated: true,
      queued: undefined,
      queueEntries: undefined,
      queueStarting: undefined,
      sent: undefined,
      items: [],
      moreHistory: false,
      loadingHistory: false,
      historyLimited: false,
      scrollPosition: undefined,
      error: message,
    });
  }

  open(id: string) {
    this.#open(id);
  }

  // Again follows the conversation already open on a new connection: what was
  // read of it stays, and the Node tells what came since.
  #open(id: string, again = false, alreadySaved = false) {
    if (id) this.watchUsage(false);
    // Browsing is a local intent. Keywire resumes these subscriptions when the
    // Node reconnects; a transient disconnect must not discard the row press.
    const node = id ? this.#activeNode : undefined;
    const remote = node?.remote;
    const hasPairedTarget = Boolean(this.snapshot.phase === "paired" && this.snapshot.nodeId);
    if (id && (this.#closed || (!remote && !hasPairedTarget)))
      throw new Error("Connect to a Network first.");

    const networkId = this.snapshot.networkId;
    const nodeKey = node?.key ?? this.snapshot.nodeId;
    const sameOpen =
      !again &&
      !alreadySaved &&
      Boolean(id) &&
      id === this.snapshot.selected &&
      nodeKey === this.snapshot.nodeId;

    if (sameOpen) {
      const subError = this.#currentSubscriptionError();
      if (subError) {
        this.#invalidateOpenSession(String(subError));
        return;
      }
      if (node?.sessions.synced && !node.sessions.get(id)) {
        this.#invalidateOpenSession("This conversation is no longer available.");
        return;
      }
      if (!node || !remote) {
        this.#resumeSelected = id;
        if (this.snapshot.scrollPosition !== this.#currentScrollPosition) {
          this.#update({ scrollPosition: this.#currentScrollPosition });
        }
        return;
      }
      if (
        this.#log &&
        this.#downloadNodeKey === node.key &&
        (this.#transcript.length > 0 || this.#liveItems.length > 0)
      ) {
        if (this.snapshot.scrollPosition !== this.#currentScrollPosition) {
          this.#update({ scrollPosition: this.#currentScrollPosition });
        }
        return;
      }
      // Subscription needs re-attaching (or session still has no content yet):
      // keep shown transcript, media, and scroll position via catch-up path.
      again = true;
    }

    if (again && this.#currentSubscriptionError()) {
      this.#invalidateOpenSession(String(this.#currentSubscriptionError()));
      return;
    }

    if (!again && !alreadySaved && this.snapshot.selected) {
      this.#saveCurrentSession();
    }

    const retainedMedia = again ? this.#media : undefined;
    this.#detachConversationHandles(again);
    const openSeq = this.#openSeq;

    let heldMedia = retainedMedia;
    let cached: CachedSession | undefined;
    if (!again) {
      if (id && networkId && nodeKey) {
        if (node?.sessions.synced && !node.sessions.get(id)) {
          this.#sessionCache.delete(networkId, nodeKey, id);
        } else {
          cached = this.#sessionCache.take(networkId, nodeKey, id);
          if (cached) {
            this.#transcript = cached.transcript;
            this.#turnRecords = cached.turnRecords;
            this.#turnsSynced = cached.turnsSynced;
            this.#liveItems = cached.liveItems;
            heldMedia = cached.media;
            this.#currentScrollPosition = cached.scrollPosition;
          }
        }
      }
      if (!cached) {
        this.#transcript = new Transcript();
        this.#turnRecords = [];
        this.#turnsSynced = false;
        this.#liveItems = [];
        this.#currentScrollPosition = undefined;
      }
    } else {
      this.#transcript.cancelLoad();
    }

    const keepUntilSynced = again || Boolean(cached);
    let from = keepUntilSynced ? this.#transcript.next : undefined;
    let needsResetOnFirstEntries = Boolean(
      keepUntilSynced &&
        !from &&
        (this.#transcript.length > 0 || this.#transcript.epoch.length > 0),
    );
    const live = this.#handoff;
    if (id) live.restart();

    const initialItems = keepUntilSynced ? this.#transcript.items(this.#liveItems) : [];

    const lockedGen = node?.generation;
    if (node && remote) {
      this.#media = new TranscriptMedia(remote, undefined, heldMedia);
      this.#mediaGeneration++;
      this.#media.setConnected(node.connection.connected);
      if (keepUntilSynced) this.#refreshMedia(initialItems);
      this.#download = new FileDownload(remote);
      this.#downloadNodeKey = node.key;
    } else if (id) {
      this.#resumeSelected = id;
      if (heldMedia || initialItems.length) {
        this.#media = new TranscriptMedia(offlineMediaRemote, undefined, heldMedia);
        this.#mediaGeneration++;
        this.#refreshMedia(initialItems);
      }
    }

    // A cached display does not establish readiness for a newly opened scope.
    this.#update({
      selected: id,
      replyHistoryReady: again && this.snapshot.replyHistoryReady,
      sessionInvalidated: false,
      ...(!again && {
        queued: cached?.queued,
        queueEntries: cached?.queueEntries,
        queueStarting: cached?.queueStarting,
        sent: cached?.sent,
        items: initialItems,
        moreHistory: this.#transcript.more,
        historyLimited: this.#transcript.limited,
        scrollPosition: this.#currentScrollPosition,
      }),
      loadingHistory: false,
      error: again ? (node?.outboxLate ?? "") : "",
    });
    if (!node || !remote) return;
    const lockedNode = node;
    const isCurrent = () =>
      !this.#closed &&
      this.#openSeq === openSeq &&
      !lockedNode.closed &&
      lockedNode.generation === lockedGen &&
      this.#activeNode?.key === lockedNode.key &&
      (this.#gathered?.selected ?? this.snapshot.selected) === id;

    const refresh = (settled = false) => {
      if (!isCurrent()) return;
      this.#liveItems = live.visible(this.#liveItems);
      const at = this.#currentScrollPosition;
      const check = settled && !live.syncing;
      if (
        check &&
        at &&
        !at.atEnd &&
        !readingTarget(at, (key) =>
          this.#transcript.offsets.has(key) || this.#liveItems.some((item) => item.id === key)
            ? key
            : undefined,
        )
      ) {
        this.#currentScrollPosition = undefined;
      }
      try {
        const items = this.#transcript.items(this.#liveItems);
        this.#refreshMedia(items);
        this.#update({
          moreHistory: this.#transcript.more,
          loadingHistory: this.#transcript.loading,
          historyLimited: this.#transcript.limited,
          // Publish the surviving anchor together with the replacement rows.
          ...(check || this.#transcript.revision !== this.snapshot.transcriptRevision
            ? { scrollPosition: this.#currentScrollPosition }
            : {}),
          items,
        });
      } catch (error) {
        this.#update({ error: String(error) });
        this.#stopLogErrorWatch();
        this.#log?.close();
        this.#stopLive?.();
        this.#liveItems = live.clear();
      }
    };

    this.#turns = this.#decoding.follow(remote, turnsCollection(id), decodeTurn, (turns) => {
      if (!isCurrent()) return;
      if (turns.error) {
        this.#invalidateOpenSession(String(turns.error));
        return;
      }
      if (keepUntilSynced && !turns.synced) return this.#update({});
      this.#turnRecords = turns.list;
      this.#turnsSynced = turns.synced;
      refresh();
    });
    let queueChanged = false;
    const publishQueue = () => {
      if (!isCurrent()) return;
      const mirror = this.#queue;
      if (!mirror) {
        queueChanged = true;
        return;
      }
      if (accessLost(mirror.error) || (keepUntilSynced && !mirror.synced)) return this.#update({});
      let queue: ReturnType<typeof decodeQueue>;
      try {
        queue = decodeQueue(Array.from(mirror.rows()));
      } catch (error) {
        this.#update({ sent: undefined, error: String(error) });
        return;
      }
      const sent = queue.sent;
      this.#update({
        sent: mirror.synced ? sent : undefined,
        queued: mirror.synced ? queue.entries.length : undefined,
        queueEntries: mirror.synced ? queue.entries : undefined,
        queueStarting: mirror.synced ? queue.starting : undefined,
      });
      void lockedNode.outbox?.settle(id, sent).catch((error) => {
        if (isCurrent()) this.#update({ error: String(error) });
      });
    };
    this.#queue = remote.mirror(queueCollection(id), publishQueue);
    if (queueChanged) publishQueue();
    this.#stopLive = followLive(
      remote,
      id,
      (items) => {
        if (!isCurrent()) return;
        live.incoming = items;
        refresh();
      },
      (error) => {
        if (!isCurrent()) return;
        if (accessLost(error)) this.#invalidateOpenSession(String(error));
        else this.#update({ error: String(error) });
      },
      (pending) => {
        if (!isCurrent()) return;
        if (pending === live.livePending) return;
        live.livePending = pending;
        refresh(!pending);
      },
    );

    let replacement: Transcript | undefined;
    const beginReplacement = (offset: bigint, epoch?: Uint8Array) => {
      needsResetOnFirstEntries = false;
      live.historyPending = true;
      // A first load can show partial rows. A replay must keep the old display intact.
      if (this.#transcript.length || this.#liveItems.length || this.#transcript.epoch.length) {
        replacement = this.#transcript.replacement(offset, epoch);
      } else {
        this.#transcript.reset(offset, epoch);
      }
    };
    let subscription = 0;
    const subscribeTranscript = (cursor: { epoch: Uint8Array; offset: bigint } | undefined) => {
      // The first batch can arrive before log() returns its handle, and a gap
      // can start another subscription even during that first batch.
      const mine = ++subscription;
      const checkSubscription = () => {
        if (mine !== subscription || !isCurrent()) return false;
        const error = this.#currentSubscriptionError();
        if (!error) {
          const failure = this.#queue?.error;
          if (failure && this.snapshot.error !== String(failure))
            this.#update({ error: String(failure) });
          return true;
        }
        this.#invalidateOpenSession(String(error));
        return false;
      };
      this.#stopLogErrorWatch();
      this.#log?.close();
      this.#log = undefined;
      const sub = remote.log(
        transcriptLog(id),
        {
          reset: (offset, epoch) => {
            if (!checkSubscription()) return;
            beginReplacement(offset, epoch);
            this.#update({ loadingHistory: false, replyHistoryReady: false });
          },
          entries: (offset, entries, synced) => {
            if (!checkSubscription()) return;
            if (needsResetOnFirstEntries) {
              beginReplacement(offset);
            } else if (
              cursor !== undefined &&
              offset !== (replacement ?? this.#transcript).nextOffset
            ) {
              // Gap or history truncation arrived without an explicit reset:
              // fall back to an authoritative tail resync from the Node.
              from = undefined;
              needsResetOnFirstEntries = true;
              live.historyPending = true;
              this.#update({ replyHistoryReady: false });
              if (isCurrent()) subscribeTranscript(undefined);
              return;
            }
            try {
              const target = replacement ?? this.#transcript;
              measured("transcriptAppend", () => target.append(offset, entries));
              const settled = live.historyPending && synced;
              live.historyPending = !synced;
              if (replacement && synced) {
                this.#transcript = replacement;
                replacement = undefined;
              }
              refresh(settled);
            } catch (error) {
              live.historyPending = true;
              this.#resumeSelected = id;
              // A synchronous failure can precede the return of the log handle.
              subscription++;
              this.#stopLogErrorWatch();
              this.#log?.close();
              this.#log = undefined;
              this.#update({ error: String(error), replyHistoryReady: false });
            }
          },
        },
        { tail: 100, from: cursor },
      );
      if (!checkSubscription()) {
        sub.close();
        return;
      }
      this.#log = sub;
      if (!checkSubscription()) return;
      queueMicrotask(checkSubscription);
      this.#logErrorTimer = setInterval(checkSubscription, 100);
    };
    subscribeTranscript(from);
  }

  async recoverSession(action: RecoveryAction): Promise<void> {
    const locked = this.#lockNode();
    const id = requireRecovery(locked.node.sessions.get(this.snapshot.selected), action);
    return this.#commands(locked.key).session.run(
      locked.key,
      id,
      action,
      (sig) => {
        const commands = new AppCommands(withSignal(locked.remote, sig));
        return action === "take-over"
          ? commands.takeOver(id)
          : commands.retry(id, action === "cancel-retry");
      },
      { remote: locked.remote },
    );
  }

  async stop(): Promise<void> {
    const locked = this.#lockNode();
    const selected = this.snapshot.selected;
    if (!selected) throw new Error("Open a conversation first.");
    const outcome = await commandWithin(
      (sig) => new AppCommands(withSignal(locked.remote, sig)).cancel(selected),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted) throw new Error(outcome.message);
    // Acceptance does not mean the agent stopped; the session mirror decides.
  }

  async answer(id: string, option: string, originNode?: string, originSession?: string) {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review the request and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review the request and try again.");
    const locked = this.#lockNode(originNode);
    const req = permissionChoice(locked.node.requests.list, id, option);
    if (originSession !== undefined && req.sessionId && req.sessionId !== originSession)
      throw new Error("The conversation changed. Review the request and try again.");
    const result = await commandWithin(
      (sig) => new AppCommands(withSignal(locked.remote, sig)).answer(id, option),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!result.accepted) throw new Error(result.message);
  }

  async answerQuestions(
    id: string,
    answers: QuestionResponses,
    originNode?: string,
    originSession?: string,
  ): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review the request and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review the request and try again.");
    const locked = this.#lockNode(originNode);
    const req = locked.node.requests.list.find((item) => item.id === id);
    if (originSession !== undefined && req?.sessionId && req.sessionId !== originSession)
      throw new Error("The conversation changed. Review the request and try again.");
    questionsChoice(locked.node.requests.list, id, answers);
    const outcome = await commandWithin(
      (sig) => new AppCommands(withSignal(locked.remote, sig)).answerQuestions(id, answers),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted) throw new Error(outcome.message);
  }

  async answerStart(
    id: string,
    choice: StartChoice | null,
    remember = false,
    originNode?: string,
    originSession?: string,
  ): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review the request and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review the request and try again.");
    const locked = this.#lockNode(originNode);
    const req = locked.node.requests.list.find((item) => item.id === id);
    if (originSession !== undefined && req?.sessionId && req.sessionId !== originSession)
      throw new Error("The conversation changed. Review the request and try again.");
    const start = startAnswer(locked.node.requests.list, id, choice);
    const outcome = await commandWithin(
      (sig) => {
        const commands = new AppCommands(withSignal(locked.remote, sig));
        return start ? commands.answerStart(id, start, remember) : commands.answer(id, "cancel");
      },
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted) throw new Error(outcome.message);
  }

  // answerSecret gives request id its values, or declines it with null. They
  // go in this one command: not in the outbox, a draft or the snapshot.
  async answerSecret(
    id: string,
    values: Readonly<Record<string, string>> | null,
    originNode?: string,
    originSession?: string,
  ): Promise<void> {
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The selected Node changed. Review the request and try again.");
    if (originSession !== undefined && originSession !== this.snapshot.selected)
      throw new Error("The conversation changed. Review the request and try again.");
    const locked = this.#lockNode(originNode);
    const req = locked.node.requests.list.find((item) => item.id === id);
    if (originSession !== undefined && req?.sessionId && req.sessionId !== originSession)
      throw new Error("The conversation changed. Review the request and try again.");
    if (values) {
      const given = secretChoice(locked.node.requests.list, id, values);
      return commandWithin((sig) => giveSecret(withSignal(locked.remote, sig), id, given), {
        ms: COMMAND_TIMEOUT_MS,
        remote: locked.remote,
      });
    }
    const outcome = await commandWithin(
      (sig) => new AppCommands(withSignal(locked.remote, sig)).answer(id, "decline"),
      { ms: COMMAND_TIMEOUT_MS, remote: locked.remote },
    );
    if (!outcome.accepted) throw new Error(outcome.message);
  }

  // stillAsked reads the requests from the locked Node anew, once, and calls fn
  // if id waits for an answer in them; without a connection it does so once
  // that same Node is connected. Never queries another Node after a switch.
  stillAsked(id: string, fn: () => void, originNode?: string): () => void {
    const node =
      originNode !== undefined ? this.#network?.node(originNode) : this.#network?.activeNode();
    if (node) {
      return node.stillAsked(id, fn);
    }
    return () => {};
  }

  nearImages(
    blobs: readonly string[],
    watcher?: object,
    visible = true,
    source = this.snapshot.media,
    recover = false,
  ) {
    // A recycled row can still belong to the previous frame during a switch.
    // Accept snapshots produced by the active TranscriptMedia instance so
    // frame-coalesced updates within the same session do not drop watchers.
    const media = this.#media;
    if (!media?.owns(source)) return;
    // Reconcile only a missing entry, and only against the active log.
    // Never fetch an id supplied by a recycled or revoked view alone.
    if (recover && blobs.some((blob) => !Object.hasOwn(media.states, blob))) {
      this.#refreshMedia();
      if (media.states !== this.snapshot.media) this.#update({});
    }
    return media.near(blobs, watcher, visible, recover);
  }

  async loadImage(blob: string, source = this.snapshot.media): Promise<void> {
    const media = this.#media;
    if (!media?.owns(source)) return;
    try {
      if (this.#downloadNodeKey !== this.#lockNode().key) return;
      await media.load(blob);
    } catch {
      // A disconnect between the press and the read affects only this card.
      media.unavailable(blob);
    }
  }

  async readSharpImage(
    blob: string,
    originNode?: string,
    signal?: AbortSignal,
  ): Promise<string | undefined> {
    if (this.#closed) return undefined;
    if (originNode !== undefined && originNode !== this.snapshot.nodeId) return undefined;
    const media = this.#media;
    if (!media || !Object.hasOwn(media.states, blob)) return undefined;
    const locked = this.#lockNode(originNode);
    if (this.#downloadNodeKey !== locked.key) return undefined;
    const loaded = await readImageDataUri(locked.remote, blob, {
      variant: new TextEncoder().encode("2048"),
      maxSize: MAX_IMAGE,
      signal,
    });
    if (this.#closed || this.#media !== media || !Object.hasOwn(media.states, blob))
      return undefined;
    return loaded.src;
  }

  #refreshMedia(items = this.#transcript.items(this.#liveItems)) {
    const attachments = this.#turnRecords
      .filter((turn) => !turn.rewound && !turn.dismissed)
      .flatMap((turn) => turn.attachments);
    this.#media?.setImages(
      collectTranscriptImages(items, attachments, this.#transcript.attachments(this.#turnRecords)),
    );
  }

  async loadEarlier(): Promise<boolean> {
    if (this.#transcript.loading || !this.#transcript.more || !this.snapshot.connected)
      return false;
    const locked = this.#lockNode();
    const id = this.snapshot.selected;
    if (!id) return false;
    const openSeq = this.#openSeq;
    const epoch = this.#transcript.epoch;
    const still = () =>
      !this.#closed &&
      !locked.node.closed &&
      locked.node.generation === locked.generation &&
      this.#activeNode?.key === locked.key &&
      this.snapshot.selected === id &&
      this.#openSeq === openSeq;
    this.#update({ loadingHistory: true });
    let loaded = false;
    try {
      loaded = await this.#transcript.earlier(
        (reqEpoch, before, limit) =>
          locked.remote.readLog(transcriptLog(id), reqEpoch, before, limit),
        (item, offset) => itemStartsTurn(item, offset, this.#turnRecords, epoch),
        this.#earlierTimeoutMs,
      );
    } catch (error) {
      if (still()) this.#update({ error: String(error) });
      return false;
    } finally {
      if (still()) {
        const items = this.#transcript.items(this.#liveItems);
        this.#refreshMedia(items);
        this.#update({
          loadingHistory: this.#transcript.loading,
          moreHistory: this.#transcript.more,
          historyLimited: this.#transcript.limited,
          items,
        });
      }
    }
    return still() && loaded;
  }

  async send(text: string, files: Attached[] = [], steer = false): Promise<void> {
    const originNode = this.snapshot.nodeId;
    const originSession = this.snapshot.selected;
    if (!originSession) throw new Error("Open a conversation first.");
    return this.sendTo(originSession, text, files, steer, originNode);
  }

  // latestSession is a session of the Node as it is now.
  async latestSession(id: string) {
    const locked = this.#lockNode();
    return latestSession(locked.remote, locked.node.sessions.copy(), id);
  }

  async sendTo(
    session: string,
    text: string,
    files: Attached[] = [],
    steer = false,
    originNode?: string,
    upload = new Upload(),
    sentId?: string,
    owns?: () => boolean,
    replace?: readonly string[],
    cardReply = false,
    beforePersist?: () => void,
  ): Promise<void> {
    if (
      owns
        ? !originNode || !localSendsFor(this).claimSend(this.snapshot.networkId, originNode, owns)
        : originNode !== undefined && originNode !== this.snapshot.nodeId
    )
      throw new Error("The selected Node changed. Review and send again.");
    const locked = this.#lockNode(originNode);
    const target = locked.node.sessions.get(session);
    const agent = target ? locked.node.activeCollections?.agents.get(target.agent) : undefined;
    if (target && ownModelUnavailable(agent, target.provider, target))
      throw new Error("Choose another model before sending.");
    validateMessage(text, files);
    const sentText = text.trim() === "" ? "" : text;
    const outbox =
      locked.node.outbox ??
      (await locked.node.ensureOutbox().catch(() => {
        throw new Error("Message recovery storage is unavailable.");
      }));
    if (locked.node.closed || locked.node.generation !== locked.generation || this.#closed)
      throw new Error("The Node is disconnected.");
    if (locked.node.uploads.has(session)) throw new Error("A message is already uploading.");
    locked.node.uploads.add(session);
    try {
      const attachments = [];
      for (const file of files) {
        const blob = await sendFile(
          file,
          (source) => new AppCommands(locked.remote).upload(source),
          upload,
        );
        const switchedConversationOnSameNode =
          originNode === undefined &&
          this.#activeNode?.key === locked.key &&
          this.snapshot.selected !== session;
        if (
          locked.node.closed ||
          locked.node.generation !== locked.generation ||
          this.#closed ||
          switchedConversationOnSameNode
        )
          throw new Error("The conversation changed during upload. Review and send again.");
        attachments.push({ blob, name: file.name });
      }
      if (locked.node.closed || locked.node.generation !== locked.generation || this.#closed)
        throw new Error("The Node is disconnected.");
      if (upload.cancelled) await upload.stopped;
      beforePersist?.();
      await outbox.send(session, sentText, attachments, steer, sentId, replace, cardReply);
    } finally {
      locked.node.uploads.delete(session);
    }
  }

  async downloadFile(
    blob: string,
    originNode?: string,
    signal?: AbortSignal,
  ): Promise<{ name: string; data: Uint8Array }> {
    if (this.snapshot.sessionInvalidated) throw new Error("This conversation is no longer open.");
    if (!this.snapshot.selected) throw new Error("Open a conversation first.");
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The Node changed.");
    const locked = this.#lockNode(originNode);
    const name = downloadName(this.snapshot.items, ownerSessionAttachments(this.snapshot), blob);
    if (this.#download && this.#downloadNodeKey === locked.key) {
      return { name, data: await this.#download.read(blob, { signal }) };
    }
    if (originNode === undefined) throw new Error("Open a conversation first.");
    const transient = new FileDownload(locked.remote);
    try {
      return { name, data: await transient.read(blob, { signal }) };
    } finally {
      transient.close();
    }
  }

  async readPreviewFile(
    blob: string,
    maxSize: number,
    originNode?: string,
    signal?: AbortSignal,
  ): Promise<{ name: string; data: Uint8Array }> {
    if (this.#closed) throw new Error("The Node is disconnected.");
    if (this.snapshot.sessionInvalidated) throw new Error("This conversation is no longer open.");
    const originSession = this.snapshot.selected;
    if (!originSession) throw new Error("Open a conversation first.");
    if (originNode !== undefined && originNode !== this.snapshot.nodeId)
      throw new Error("The Node changed.");
    const locked = this.#lockNode(originNode);
    if (this.#downloadNodeKey !== locked.key) throw new Error("Open a conversation first.");
    const openSeq = this.#openSeq;
    const still = () =>
      !this.#closed &&
      !locked.node.closed &&
      locked.node.generation === locked.generation &&
      this.#activeNode?.key === locked.key &&
      !this.snapshot.sessionInvalidated &&
      this.#downloadNodeKey === locked.key &&
      this.#openSeq === openSeq &&
      this.snapshot.selected === originSession;
    const name = downloadName(this.snapshot.items, ownerSessionAttachments(this.snapshot), blob);
    const limit = Math.min(Math.max(1, maxSize), MAX_FILE_BYTES);
    const transient = new FileDownload(locked.remote);
    try {
      const data = await transient.read(blob, { maxSize: limit, signal });
      if (!still()) throw new CancelledError("Download cancelled.");
      return { name, data };
    } finally {
      transient.close();
    }
  }

  checkMessage(id: string, originNode?: string) {
    const node = originNode !== undefined ? this.#network?.node(originNode) : this.#activeNode;
    return node?.outbox?.check(id);
  }
  dismissMessage(id: string, originNode?: string) {
    const node = originNode !== undefined ? this.#network?.node(originNode) : this.#activeNode;
    return node?.outbox?.dismiss(id);
  }

  async workspaceTerminal(session: string, terminal: string, start: boolean) {
    return this.#openTerminal(
      session,
      { session, terminal, start },
      start
        ? "Terminal start was not confirmed. Check the session before starting another terminal."
        : undefined,
    );
  }

  async agentTerminal(
    session: string,
    opts: {
      cols?: number;
      rows?: number;
      observe?: boolean;
      history?: number;
      resumed?: boolean;
      display?: TerminalDisplayFacts;
    } = {},
  ) {
    return this.#openTerminal(session, {
      session,
      native: true,
      cols: opts.cols,
      rows: opts.rows,
      observe: opts.observe,
      history: opts.history,
      resumed: opts.resumed,
      display: opts.display,
    });
  }

  async #openTerminal(
    session: string,
    target: Parameters<typeof openTerminal>[1],
    timeoutMessage?: string,
  ) {
    const locked = this.#lockNode();
    if (session !== this.snapshot.selected)
      throw new Error("Select the terminal's conversation first.");
    if (locked.node.terminalChannels.size + locked.node.terminalOpening >= 2)
      throw new Error("Too many terminal views.");
    const openSeq = this.#openSeq;
    const { signal } = locked.node.terminalAccess;
    const isCurrent = () =>
      !signal.aborted &&
      this.#openSeq === openSeq &&
      !this.#closed &&
      !locked.node.closed &&
      locked.node.generation === locked.generation &&
      this.#activeNode?.key === locked.key &&
      session === this.snapshot.selected;
    locked.node.terminalOpening++;
    let channel: Awaited<ReturnType<typeof openWorkspaceTerminal>>;
    try {
      channel = await readWithin((sig) => openTerminal(withSignal(locked.remote, sig), target), {
        signal,
        message: timeoutMessage,
        release: (late) => late.end(),
      });
    } finally {
      locked.node.terminalOpening--;
    }
    if (!isCurrent()) {
      channel.end();
      throw new Error("The selected Node or conversation changed.");
    }
    locked.node.terminalChannels.add(channel);
    return {
      ...channel,
      upload: async (file: Blob) => {
        if (!isCurrent()) throw new Error("The selected Node or conversation changed.");
        const blob = await locked.remote.writeBlob("upload/", file);
        if (!isCurrent()) throw new Error("The selected Node or conversation changed.");
        return blob;
      },
      end: () => {
        if (locked.node.terminalChannels.delete(channel)) channel.end();
      },
    };
  }

  // Forgets what was read of the open conversation but its history.
  #dropConversation() {
    this.#turnRecords = [];
    this.#turnsSynced = false;
    this.#liveItems = this.#handoff.clear();
    this.#media = undefined;
    this.#mediaGeneration++;
    this.#currentScrollPosition = undefined;
  }

  async #release(keepRows = false, signal?: AbortSignal) {
    const generation = this.#generation;
    this.#openSeq++;
    this.#stopLogErrorWatch();
    this.#transcript.cancelLoad();
    this.#unwatchStanding?.();
    this.#unwatchStanding = undefined;
    this.#attachSubclients(undefined, undefined, keepRows);
    if (!keepRows) this.#lastHours = undefined;
    this.mentions.attachNetwork(undefined);
    this.machineSearch.close();
    this.#guest?.close();
    this.#guest = undefined;
    this.#dialers = undefined;
    this.#stopReconnect?.();
    this.#stopReconnect = undefined;
    this.#unwatchPeers?.();
    this.#unwatchPeers = undefined;
    this.#unwatchWrites?.();
    this.#unwatchWrites = undefined;
    this.#guard = undefined;
    this.#unwatchRoster?.();
    this.#unwatchRoster = undefined;
    this.#queue?.close();
    this.#queue = undefined;
    this.#turns?.close();
    this.#turns = undefined;
    this.#download?.close();
    this.#download = undefined;
    this.#downloadNodeKey = "";
    this.#media?.close(keepRows);
    this.#log?.close();
    this.#log = undefined;
    this.#stopLive?.();
    this.#stopLive = undefined;
    if (!keepRows) this.#dropConversation();
    this.#hours?.close();
    this.#hours = undefined;
    this.#sidebarCache.clear();
    const network = this.#network;
    this.#network = undefined;
    this.#device = undefined;
    if (keepRows) this.#left = network ?? this.#left;
    else {
      this.#left = undefined;
      this.#emitNetwork();
    }
    if (network) {
      // close stops transport and registers outbox writers before it waits
      // for State. Readers also respect that barrier if close never settles.
      await within(network.close(keepRows), { ms: 4000, signal }).catch((error) => {
        if (!(error instanceof TimeoutError)) throw error;
      });
    }
    if (generation !== this.#generation || (keepRows && network !== this.#left)) return;
    const unsent = keepRows && network?.activeNode()?.unsent;
    if (!this.#closed && unsent) this.#update({ unsent });
    if (!this.#closed && this.snapshot.sessionsReady) this.#update({ sessionsReady: false });
  }

  async projectBranch(path: string, signal?: AbortSignal): Promise<string> {
    const locked = this.#lockNode(undefined, false);
    const branch = await readWithin((sig) => readBranch(withSignal(locked.remote, sig), path), {
      ms: READ_TIMEOUT_MS,
      signal,
    });
    if (locked.node.closed || locked.node.generation !== locked.generation)
      throw new Error("The Node connection changed.");
    return branch;
  }

  async close() {
    this.#closed = true;
    this.accountSwitches.prune(() => false);
    this.#cancelRecovery();
    for (const commands of this.#commandsByNode.values()) commands.clearRecoveries();
    this.#sessionCache.clear();
    this.plugins.detach();
    this.cancelPairing();
    await this.drafts.flush();
    await this.sidebarSeen.close();
    await this.#release();
    this.#listeners.clear();
    this.#networkListeners.clear();
  }
}
