import { fromBinary } from "@bufbuild/protobuf";
import type { Mirror, Remote } from "@openvandra/keywire/state";
import {
  AGENT_COMMANDS,
  AGENT_INSTALLATIONS,
  AGENTS,
  type Agent,
  type AgentInstallations,
  CHILD_DEFAULTS,
  type ChildDefaults,
  CONNECTIONS,
  type Connection,
  DEVICES,
  type Device,
  decodeAgent,
  decodeAgentInstallations,
  decodeChildDefaults,
  decodeConnection,
  decodeDevice,
  decodePrices,
  decodeProvider,
  decodeProviderLimits,
  decodeRequest,
  decodeRouter,
  decodeRouterSettings,
  decodeSession,
  decodeSessionCommands,
  decodeSessionUsage,
  decodeVoice,
  EXIT_ENGINES,
  EXIT_PARTICIPATION,
  type ExitEngines,
  ExitEnginesSchema,
  type ExitParticipation,
  ExitParticipationSchema,
  LIMITS,
  limitsId,
  newId,
  type openWorkspaceTerminal,
  PRICES,
  PROJECT_CHILD_DEFAULTS,
  PROJECTS,
  PROVIDERS,
  type Prices,
  type Project,
  ProjectSchema,
  type Provider,
  ProviderKind,
  type ProviderLimits,
  REQUESTS,
  type Request,
  ROUTER_SETTINGS,
  ROUTERS,
  type RouterInfo,
  type RouterSettings,
  SESSIONS,
  type Session,
  type SessionCommands,
  SessionState,
  type SessionUsage,
  USAGE,
  VOICE,
  type Voice,
} from "@vandra/app";
import { Storage } from "nsh";
import { CollectionStore } from "./collection-store.ts";
import type { Decoding } from "./decoding.ts";
import { isPhone } from "./device-os.ts";
import { NodeHomeIndex } from "./node-home.ts";
import { NodeConnectionState } from "./node-state.ts";
import { Outbox, type Unsent } from "./outbox.ts";
import { beingStored, STORING, storeLast, within } from "./outbox-storing.ts";
import { guardWrites, type WriteGuard } from "./write-guard.ts";

// Keep active-only collections resident on desktop for 60 s after switching away.
export const DESKTOP_ACTIVE_GRACE_MS = 60_000;

const baseCollections = ["sessions", "projects", "requests", "connections"] as const;

export const outboxStorageKey = (ownKey: string, nodeKey: string) => `outbox:${ownKey}:${nodeKey}`;

const uncleared = new Set<string>();
const removalKey = (key: string) => `removed:${key}`;

async function eraseOutbox(key: string) {
  await Storage.removeItem(key).catch(() => Storage.setItem(key, "[]"));
  // Only lift the fence once there are no commands left to replay.
  await Storage.removeItem(removalKey(key));
  uncleared.delete(key);
}

type RecoverRemoved = (id: string, text: string) => Promise<boolean>;
type QueuedText = { id: string; text: string };

// Only unsent text survives, never commands, previews or old destinations.
function removedText(messages: Unsent[], queued: QueuedText[] = []) {
  const texts = new Map<string, string>();
  const ids = new Set(messages.map((m) => m.sentId));
  for (const m of messages)
    if (m.status !== "accepted" && m.text) texts.set(m.sentId ?? m.id, m.text);
  for (const row of queued) if (!ids.has(row.id) && row.text) texts.set(row.id, row.text);
  return [...texts.values()].join("\n\n");
}

// An outbox is an array. A removed Node may instead have a text-only record
// while the draft store is unavailable. It can never be resumed as a command.
function removedDraft(raw: string | null): { removed: string; text: string } | undefined {
  if (!raw?.startsWith("{")) return;
  const row = JSON.parse(raw);
  if (typeof row.removed !== "string" || row.removed.length !== 26 || typeof row.text !== "string")
    throw new Error("Invalid removed messages.");
  return row;
}

export async function clearOutboxStorage(
  ownKey: string,
  nodeKey: string,
  recover?: { queued: QueuedText[]; save: RecoverRemoved },
): Promise<void> {
  if (!ownKey || !nodeKey) return;
  const key = outboxStorageKey(ownKey, nodeKey);
  const last = await beingStored(key);
  // The payload may resist both deletion and replacement. Record the
  // removal separately and retain any earlier text awaiting recovery.
  const marker = recover ? await Storage.getItem(removalKey(key)).catch(() => null) : null;
  try {
    if (marker === null) await Storage.setItem(removalKey(key), recover ? "1" : "discard");
  } catch {
    uncleared.add(key);
  }
  if (recover && marker !== "discard") {
    let messages = last;
    let held: ReturnType<typeof removedDraft>;
    if (!messages?.length) {
      try {
        const raw = await Storage.getItem(key);
        held = removedDraft(raw) ?? removedDraft(marker);
        if (!held && !messages) messages = Outbox.saved(raw);
      } catch {
        console.warn("The removed Node's saved messages could not be read.");
        return;
      }
    }
    if (!held) {
      const text = removedText(messages ?? [], recover.queued);
      if (text) {
        held = { removed: newId(), text };
        const draft = JSON.stringify(held);
        // Keep the same recovery ID if only the separate key is writable.
        try {
          await Storage.setItem(key, draft).catch(() => Storage.setItem(removalKey(key), draft));
        } catch {
          // Do not merge without a durable recovery ID.
          return;
        }
      }
    }
    if (held && !(await recover.save(held.removed, held.text))) return;
  }
  await eraseOutbox(key).catch(() => {});
}

export type TerminalChannel = Awaited<ReturnType<typeof openWorkspaceTerminal>>;

export interface ActiveCollections {
  agents: CollectionStore<Agent>;
  providers: CollectionStore<Provider>;
  limits: CollectionStore<ProviderLimits>;
  exitEngines: CollectionStore<ExitEngines>;
  exitParticipation: CollectionStore<ExitParticipation>;
  usage: CollectionStore<SessionUsage>;
  prices: CollectionStore<Prices>;
  childDefaults: CollectionStore<ChildDefaults>;
  projectDefaults: CollectionStore<ChildDefaults>;
  routers: CollectionStore<RouterInfo>;
  routerSettings: CollectionStore<RouterSettings>;
  voice: CollectionStore<Voice>;
  offeredCommands: CollectionStore<SessionCommands>;
  devices: CollectionStore<Device>;
  installations: CollectionStore<AgentInstallations>;
}

// Only expose a lent plan under the local bridge id. Two Exits can both
// report home:claude, and neither is the runner's own sign-in.
export function providerLimits(col: ActiveCollections) {
  const rows = new Map(col.limits.list.map((row) => [row.provider, row]));
  for (const p of col.providers.list) {
    if (p.kind !== ProviderKind.BRIDGE || !p.exitId) continue;
    rows.delete(p.id);
    if (col.exitParticipation.entries.get("node")?.off !== false) continue;
    const offer = col.exitEngines.entries.get(p.exitId);
    if (offer?.exitId !== p.exitId) continue;
    const key = limitsId(p.engineProvider, p.engine);
    const row = offer.engines?.limits.find((plan) => plan.provider === key);
    if (!row) continue;
    const windows = row.windows.filter((w) => w.agent === p.engine);
    if (windows.length) rows.set(p.id, { ...row, provider: p.id, windows });
  }
  return col.limits.synced || rows.size ? rows : undefined;
}

export interface NodeStoreOptions {
  key: string;
  noiseKey: Uint8Array<ArrayBuffer>;
  resourceId: string;
  name: string;
  os: string;
  relays: readonly string[];
  remote: Remote;
  decoding: Decoding;
  ownKey: string;
  initiallyDisconnected?: boolean;
  /** Override active-collection retention window (defaults to 60s on desktop, 0ms on phone). */
  activeGraceMs?: number;
  /** The same Node on the connection before, closed with its rows kept. */
  held?: NodeStore;
  onActiveData?: (node: NodeStore, kind: string) => void;
  onBaseData?: (
    node: NodeStore,
    kind: "sessions" | "projects" | "requests" | "connections",
  ) => void;
  onOutboxChange?: (node: NodeStore) => void;
  recoverRemoved?: RecoverRemoved;
  onOutboxError?: (node: NodeStore, error: unknown) => void;
}

/**
 * Single authoritative resident state for one Node in a Network.
 *
 * Base collections (sessions, projects, requests, connections) stay open for
 * the lifetime of the NodeStore so switching Nodes never re-fetches or
 * re-decodes them. Active-only collections (agents, providers, limits, usage,
 * etc.) are opened when focused and retained for 60s on desktop after switch.
 *
 * Outbox, upload lock, terminal slots, WriteGuard, and stillAsked watchers are
 * also scoped here so in-flight writes stay locked to the originating Node.
 */
export class NodeStore {
  readonly key: string;
  readonly noiseKey: Uint8Array<ArrayBuffer>;
  readonly remote: Remote;
  readonly guard: WriteGuard;
  readonly connection: NodeConnectionState;

  // Base resident collections: exactly one mirror per collection per Node.
  readonly sessions: CollectionStore<Session>;
  readonly projects: CollectionStore<Project>;
  readonly requests: CollectionStore<Request>;
  readonly connections: CollectionStore<Connection>;

  // Active-only collections (present while active or within desktop grace period).
  #activeCollections?: ActiveCollections;
  #heldActive?: ActiveCollections;
  #onBaseData: NodeStoreOptions["onBaseData"];
  #checkingAccess = false;
  #activeUnsubs: (() => void)[] = [];
  #graceTimer?: ReturnType<typeof setTimeout>;
  #active = false;
  #closed = false;
  #inRoster = true;
  #generation = 1;

  // Per-Node write isolation state (1A item 3).
  #outbox?: Outbox;
  #outboxStarting?: Promise<Outbox>;
  // Read from storage or about to be: not to be sent from yet.
  #outboxOpening?: Outbox;
  #outboxForbidden = false;
  /** Why this Node's messages are not read yet, while earlier ones are stored. */
  outboxLate = "";
  /** Once closed, settles when nothing of its outbox is being written. */
  stored: Promise<unknown> = Promise.resolve();
  // What the connection before had unsent, until this one's outbox is read.
  #heldUnsent: Unsent[] = [];
  /** The conversations a message with files is on its way to. */
  readonly uploads = new Set<string>();
  get uploading() {
    return this.uploads.size > 0;
  }
  terminalOpening = 0;
  readonly terminalChannels = new Set<TerminalChannel>();
  #stillAskedStops = new Set<() => void>();

  // O(1) index of unanswered requests per sessionId.
  #waitingByRequest = new Map<string, string>();
  #waitingCounts = new Map<string, number>();
  #waitingListeners = new Map<string, Set<(waiting: boolean) => void>>();
  #waitingChangeListeners = new Set<(sessionIds: readonly string[]) => void>();
  #homeIndex?: NodeHomeIndex;

  #decoding: Decoding;
  #ownKey: string;
  #activeGraceMs: number;
  #onActiveData?: (node: NodeStore, kind: string) => void;
  #onOutboxChange?: (node: NodeStore) => void;
  #recoverRemoved?: RecoverRemoved;
  #onOutboxError?: (node: NodeStore, error: unknown) => void;
  #unwatchRemote: () => void;
  #baseUnsubs: (() => void)[] = [];

  constructor(opts: NodeStoreOptions) {
    // The watchers below live on: through opts they would keep held.
    this.#onBaseData = opts.onBaseData;
    this.key = opts.key;
    this.noiseKey = Uint8Array.from(opts.noiseKey);
    this.remote = opts.remote;
    this.guard = guardWrites(opts.remote);
    this.#decoding = opts.decoding;
    this.#ownKey = opts.ownKey;
    this.#activeGraceMs = opts.activeGraceMs ?? (isPhone() ? 0 : DESKTOP_ACTIVE_GRACE_MS);
    this.#onActiveData = opts.onActiveData;
    this.#onOutboxChange = opts.onOutboxChange;
    this.#recoverRemoved = opts.recoverRemoved;
    this.#onOutboxError = opts.onOutboxError;

    this.connection = new NodeConnectionState({
      name: opts.name,
      os: opts.os,
      relays: opts.relays,
      resourceId: opts.resourceId,
      initiallyDisconnected: opts.initiallyDisconnected,
    });

    const isBackground = () => !this.#active;
    this.#heldActive = opts.held?.activeCollections;
    // Not selected in time, the Node lets go of them as if just switched from.
    if (this.#heldActive)
      this.#graceTimer = setTimeout(() => {
        this.#graceTimer = undefined;
        this.#heldActive = undefined;
      }, this.#activeGraceMs);
    this.#heldUnsent = opts.held?.unsent ?? [];

    this.sessions = new CollectionStore(
      this.remote,
      SESSIONS,
      decodeSession,
      this.#decoding,
      isBackground,
      undefined,
      opts.held?.sessions,
    );
    this.sessions.defineCounter(
      "running",
      (session) =>
        !session.unlisted &&
        (session.state === SessionState.RUNNING || session.state === SessionState.CANCELLING),
    );
    this.sessions.defineIndex("byActive", {
      filter: (session) => !session.unlisted,
      sortKey: (session) => Math.max(Number(session.activeMs), Number(session.createdMs)),
    });

    this.projects = new CollectionStore(
      this.remote,
      PROJECTS,
      (data) => fromBinary(ProjectSchema, data),
      this.#decoding,
      isBackground,
      undefined,
      opts.held?.projects,
    );
    this.projects.defineCounter("visible", (project) => !project.hidden);

    this.requests = new CollectionStore(
      this.remote,
      REQUESTS,
      decodeRequest,
      this.#decoding,
      isBackground,
      undefined,
      opts.held?.requests,
    );

    this.connections = new CollectionStore(
      this.remote,
      CONNECTIONS,
      decodeConnection,
      this.#decoding,
      isBackground,
      undefined,
      opts.held?.connections,
    );

    this.#baseUnsubs.push(
      this.requests.watchChangedIds((ids) => this.#recomputeWaitingSessions(ids)),
      this.#decoding.watchAccess(() => this.checkAccess()),
    );
    for (const kind of baseCollections) {
      this.#baseUnsubs.push(
        this[kind].watchList(() => {
          if (!this.#checkingAccess) this.#onBaseData?.(this, kind);
        }),
      );
    }
    if (opts.held) this.#recomputeWaitingSessions();

    this.#unwatchRemote = this.remote.watch((state) => {
      this.connection.setRemoteState(state);
    });
  }

  get active(): boolean {
    return this.#active;
  }

  // Base collections stay visible in the sidebar even when this Node
  // has no active subscriptions. Report a denial after the store closes
  // so a disconnected sidebar cannot fall back to its previous rows.
  checkAccess(): void {
    if (this.#closed || this.#checkingAccess) return;
    for (const kind of baseCollections) {
      const store = this[kind];
      if (store.closed) continue;
      this.#checkingAccess = true;
      try {
        store.checkAccess();
      } finally {
        this.#checkingAccess = false;
      }
      if (store.closed) this.#onBaseData?.(this, kind);
    }
    const active = this.#activeCollections;
    if (!active) return;
    for (const store of Object.values(active)) {
      if (store.closed) continue;
      if (store !== active.providers) {
        store.checkAccess();
        continue;
      }
      // As with the sidebar, publish a denial only after the mirror closes.
      // The owner must discard pending credentials in that same update.
      this.#checkingAccess = true;
      try {
        store.checkAccess();
      } finally {
        this.#checkingAccess = false;
      }
      if (store.closed) this.#onActiveData?.(this, "providers");
    }
  }

  get closed(): boolean {
    return this.#closed;
  }

  get inRoster(): boolean {
    return this.#inRoster;
  }

  get generation(): number {
    return this.#generation;
  }

  get activeCollections(): ActiveCollections | undefined {
    return this.#activeCollections;
  }

  get outbox(): Outbox | undefined {
    return this.#outbox;
  }

  get unsent(): Unsent[] {
    return this.#outbox?.list() ?? this.#heldUnsent;
  }

  /** Lazily creates and retains the incremental HomePage index for this Node. */
  home(now?: number): NodeHomeIndex {
    if (!this.#homeIndex) {
      this.#homeIndex = new NodeHomeIndex(this, now);
    } else {
      this.#homeIndex.ensureUsageBound();
    }
    return this.#homeIndex;
  }

  hasWaitingRequest(sessionId: string): boolean {
    return (this.#waitingCounts.get(sessionId) ?? 0) > 0;
  }

  watchWaitingSession(
    sessionId: string,
    fn: (waiting: boolean) => void,
    emitInitial = false,
  ): () => void {
    let set = this.#waitingListeners.get(sessionId);
    if (!set) {
      set = new Set();
      this.#waitingListeners.set(sessionId, set);
    }
    set.add(fn);
    if (emitInitial) fn(this.hasWaitingRequest(sessionId));
    return () => {
      set.delete(fn);
      if (set.size === 0) this.#waitingListeners.delete(sessionId);
    };
  }

  /** Fires after waiting counts update, with only session IDs whose waiting state flipped. */
  watchWaitingChanges(fn: (sessionIds: readonly string[]) => void): () => void {
    this.#waitingChangeListeners.add(fn);
    return () => {
      this.#waitingChangeListeners.delete(fn);
    };
  }

  #recomputeWaitingSessions(ids: Iterable<string> = this.requests.entries.keys()): void {
    const before = new Map<string, boolean>();
    const count = (id: string, delta: number) => {
      if (!before.has(id)) before.set(id, this.hasWaitingRequest(id));
      const next = (this.#waitingCounts.get(id) ?? 0) + delta;
      if (next) this.#waitingCounts.set(id, next);
      else this.#waitingCounts.delete(id);
    };
    for (const id of ids) {
      const previous = this.#waitingByRequest.get(id);
      const request = this.requests.get(id);
      const next = request && !request.answer ? request.sessionId : undefined;
      if (previous === next) continue;
      if (previous) {
        this.#waitingByRequest.delete(id);
        count(previous, -1);
      }
      if (next) {
        this.#waitingByRequest.set(id, next);
        count(next, 1);
      }
    }
    const changed = [...before.keys()].filter(
      (id) => before.get(id) !== this.hasWaitingRequest(id),
    );
    for (const sessionId of changed) {
      const listeners = this.#waitingListeners.get(sessionId);
      if (!listeners || listeners.size === 0) continue;
      const waiting = this.hasWaitingRequest(sessionId);
      for (const fn of [...listeners]) fn(waiting);
    }
    if (changed.length > 0 && this.#waitingChangeListeners.size > 0) {
      for (const fn of [...this.#waitingChangeListeners]) fn(changed);
    }
  }

  /** Updates metadata from roster reconciliation without touching mirrors. */
  updateRosterMeta(meta: {
    name: string;
    os: string;
    relays: readonly string[];
    resourceId: string;
  }): void {
    if (this.#closed) return;
    this.connection.set({
      name: meta.name,
      os: meta.os,
      relays: meta.relays,
      resourceId: meta.resourceId,
    });
  }

  /** Marks this Node as active, opening active collections if not already retained. */
  activate(): void {
    if (this.#closed) return;
    this.#active = true;
    if (this.#graceTimer !== undefined) {
      clearTimeout(this.#graceTimer);
      this.#graceTimer = undefined;
    }
    if (!this.#activeCollections) {
      this.#openActiveCollections();
    }
    this.#homeIndex?.ensureUsageBound();
    this.#decoding.recheckErrors();
    void this.ensureOutbox().catch((error) => this.#onOutboxError?.(this, error));
  }

  /**
   * Marks this Node as inactive when focus switches to another Node.
   * View-exclusive terminals close immediately; active collections stay warm
   * for activeGraceMs on desktop (60s) and release immediately on phone (0ms).
   * Base collections and in-flight outbox/writes remain alive.
   */
  deactivate(): void {
    if (this.#closed) return;
    this.#active = false;
    this.closeTerminals();
    this.#decoding.recheckErrors();
    if (!this.#activeCollections) return;
    if (this.#activeGraceMs <= 0) {
      this.#closeActiveCollections();
      return;
    }
    if (this.#graceTimer === undefined) {
      this.#graceTimer = setTimeout(() => {
        this.#graceTimer = undefined;
        if (!this.#active && !this.#closed) {
          this.#closeActiveCollections();
        }
      }, this.#activeGraceMs);
    }
  }

  /** Prevents any new Outbox from starting on this Node (used during forget). */
  forbidOutbox(): void {
    this.#outboxForbidden = true;
    this.#outboxOpening?.close();
  }

  /** Resolves with this Node's Outbox if one is started or currently starting. */
  async settleOutbox(): Promise<Outbox | undefined> {
    this.#outboxForbidden = true;
    if (this.#outbox) return this.#outbox;
    if (!this.#outboxStarting) return undefined;
    return this.#outboxStarting.catch(() => undefined);
  }

  /** Ensures this Node's own Outbox is started and returns it. */
  ensureOutbox(): Promise<Outbox> {
    if (this.#closed || this.#outboxForbidden)
      return Promise.reject(new Error("The Node is closed."));
    if (this.#outbox) return Promise.resolve(this.#outbox);
    if (this.#outboxStarting) return this.#outboxStarting;
    const namespace = outboxStorageKey(this.#ownKey, this.key);
    const outbox = new Outbox(
      this.remote,
      {
        read: async () => {
          const raw = await Storage.getItem(namespace);
          const marker = await Storage.getItem(removalKey(namespace));
          let held = marker === "discard" ? undefined : (removedDraft(raw) ?? removedDraft(marker));
          if (!held && marker === null && !uncleared.has(namespace)) return raw;
          // Removal may have stopped after marking the array but before saving its text.
          if (!held && marker === "1") {
            const text = removedText(Outbox.saved(raw));
            if (text) {
              if (this.#closed || this.#outboxForbidden) throw new Error("The Node is closed.");
              held = { removed: newId(), text };
              const saving = Storage.setItem(removalKey(namespace), JSON.stringify(held));
              void storeLast(
                namespace,
                saving.catch(() => {}),
              );
              await saving;
            }
          }
          if (held && !(await this.#recoverRemoved?.(held.removed, held.text)))
            throw new Error("Earlier messages could not be saved to drafts.");
          if (this.#closed || this.#outboxForbidden) throw new Error("The Node is closed.");
          const clearing = eraseOutbox(namespace);
          void storeLast(
            namespace,
            clearing.catch(() => {}),
          );
          await clearing.catch(() => {
            throw new Error("Earlier messages could not be cleared.");
          });
          return null;
        },
        write: (value) => Storage.setItem(namespace, value),
      },
      this.#ownKey,
      () => this.#onOutboxChange?.(this),
    );
    this.#outboxOpening = outbox;
    const before = beingStored(namespace);
    let late = false;
    const read = async () => {
      if (before) {
        const unsent = await within(before, STORING).catch((error) => {
          late = true;
          throw error;
        });
        this.#holdUnsent(unsent);
        if (this.#closed || this.#outboxForbidden) throw new Error("The Node is closed.");
      }
      await outbox.start();
    };
    const starting = read()
      .then(async () => {
        if (this.#closed || this.#outboxForbidden) {
          outbox.close();
          await outbox.drain();
          throw new Error("The Node is closed.");
        }
        this.#outbox = outbox;
        this.#heldUnsent = [];
        this.#outboxOpening = undefined;
        this.#outboxStarting = undefined;
        this.#onOutboxChange?.(this);
        return outbox;
      })
      .catch(async (error) => {
        outbox.close();
        await outbox.drain();
        this.#outboxOpening = undefined;
        this.#outboxStarting = undefined;
        if (before && late && !this.outboxLate) {
          this.outboxLate = String(error);
          void before.then((unsent) => this.#readLate(unsent));
        }
        throw error;
      });
    this.#outboxStarting = starting;
    return starting;
  }

  #holdUnsent(unsent: Unsent[] | undefined): void {
    if (this.#closed || !unsent) return;
    this.#heldUnsent = unsent;
    this.#onOutboxChange?.(this);
  }

  #readLate(unsent: Unsent[] | undefined): void {
    if (this.#closed || this.#outboxForbidden) return;
    this.outboxLate = "";
    this.#onOutboxError?.(this, "");
    if (this.#outbox) return;
    this.#holdUnsent(unsent);
    this.ensureOutbox().catch((error) => {
      if (!this.#closed && !this.#outboxForbidden) this.#onOutboxError?.(this, error);
    });
  }

  /** Closes all active terminal views on this Node. */
  closeTerminals(): void {
    for (const channel of this.terminalChannels) channel.end();
    this.terminalChannels.clear();
  }

  /**
   * Watches this Node alone for a single unanswered request. Never probes
   * another Node's remote even if focus switches while this Node is offline.
   */
  stillAsked(id: string, fn: () => void): () => void {
    if (this.#closed) return () => {};
    let mirror: Mirror | undefined;
    let unwatch: (() => void) | undefined;
    const stop = () => {
      this.#stillAskedStops.delete(stop);
      unwatch?.();
      unwatch = undefined;
      mirror?.close();
      mirror = undefined;
    };
    const look = () => {
      mirror?.close();
      mirror = undefined;
      if (this.#closed || !this.connection.connected || this.remote.state === "closed") return;
      const made = this.remote.mirror(REQUESTS, () => {
        if (mirror !== made || !made.synced) return;
        let request: Request | undefined;
        try {
          request = Array.from(made.rows(), (row) => decodeRequest(row.data)).find(
            (candidate) => candidate.id === id,
          );
        } finally {
          stop();
        }
        if (request && !request.answer) fn();
      });
      mirror = made;
    };
    this.#stillAskedStops.add(stop);
    unwatch = this.connection.watchField("connected", (connected) => {
      if (connected) look();
    });
    look();
    return stop;
  }

  #openActiveCollections(): void {
    const isBackground = () => !this.#active;
    const held = this.#heldActive;
    this.#heldActive = undefined;
    const open = <T>(
      collection: string,
      decode: (data: Uint8Array) => T,
      kind: string,
      before: CollectionStore<T> | undefined,
    ): CollectionStore<T> => {
      const store = new CollectionStore(
        this.remote,
        collection,
        decode,
        this.#decoding,
        isBackground,
        undefined,
        before,
        true,
      );
      this.#activeUnsubs.push(
        store.watchList(() => {
          if (!this.#checkingAccess || kind !== "providers") this.#onActiveData?.(this, kind);
        }),
      );
      return store;
    };

    this.#activeCollections = {
      agents: open(AGENTS, decodeAgent, "agents", held?.agents),
      providers: open(PROVIDERS, decodeProvider, "providers", held?.providers),
      limits: open(LIMITS, decodeProviderLimits, "limits", held?.limits),
      exitEngines: open(
        EXIT_ENGINES,
        (data) => fromBinary(ExitEnginesSchema, data),
        "limits",
        held?.exitEngines,
      ),
      exitParticipation: open(
        EXIT_PARTICIPATION,
        (data) => fromBinary(ExitParticipationSchema, data),
        "limits",
        held?.exitParticipation,
      ),
      usage: open(USAGE, decodeSessionUsage, "usage", held?.usage),
      prices: open(PRICES, decodePrices, "prices", held?.prices),
      childDefaults: open(
        CHILD_DEFAULTS,
        decodeChildDefaults,
        "childDefaults",
        held?.childDefaults,
      ),
      projectDefaults: open(
        PROJECT_CHILD_DEFAULTS,
        decodeChildDefaults,
        "projectDefaults",
        held?.projectDefaults,
      ),
      routers: open(ROUTERS, decodeRouter, "routers", held?.routers),
      routerSettings: open(
        ROUTER_SETTINGS,
        decodeRouterSettings,
        "routerSettings",
        held?.routerSettings,
      ),
      voice: open(VOICE, decodeVoice, "voice", held?.voice),
      offeredCommands: open(
        AGENT_COMMANDS,
        decodeSessionCommands,
        "offeredCommands",
        held?.offeredCommands,
      ),
      devices: open(DEVICES, decodeDevice, "devices", held?.devices),
      installations: open(
        AGENT_INSTALLATIONS,
        decodeAgentInstallations,
        "installations",
        held?.installations,
      ),
    };
  }

  #closeActiveCollections(keepRows = false): void {
    for (const unsub of this.#activeUnsubs) unsub();
    this.#activeUnsubs = [];
    const col = this.#activeCollections;
    if (!keepRows) this.#activeCollections = undefined;
    if (!col) return;
    col.agents.close(keepRows);
    col.providers.close(keepRows);
    col.limits.close(keepRows);
    col.exitEngines.close(keepRows);
    col.exitParticipation.close(keepRows);
    col.usage.close(keepRows);
    col.prices.close(keepRows);
    col.childDefaults.close(keepRows);
    col.projectDefaults.close(keepRows);
    col.routers.close(keepRows);
    col.routerSettings.close(keepRows);
    col.voice.close(keepRows);
    col.offeredCommands.close(keepRows);
    col.devices.close(keepRows);
    col.installations.close(keepRows);
  }

  /**
   * Permanently closes this NodeStore (used when removed from roster,
   * conflicted, revoked, or shutting down the Network). Always closes the
   * underlying Remote so keywire releases its slot and stops traffic.
   * keepRows leaves what was read on screen until a successor holds it.
   */
  close(keepRows = false): void {
    if (this.#closed) return;
    if (keepRows) this.checkAccess();
    this.#closed = true;
    this.#inRoster = false;
    this.#active = false;
    this.#generation++;
    clearTimeout(this.#graceTimer);
    this.#graceTimer = undefined;
    this.closeTerminals();
    if (keepRows) this.connection.set({ connected: false, connection: "connecting" });
    else {
      this.#homeIndex?.close();
      this.#homeIndex = undefined;
    }
    this.#heldActive = undefined;
    for (const stop of [...this.#stillAskedStops]) stop();
    this.#stillAskedStops.clear();
    this.#heldUnsent = keepRows ? this.unsent : [];
    const outbox = this.#outbox;
    const last = outbox ?? this.#outboxOpening;
    last?.close();
    this.stored = storeLast(
      outboxStorageKey(this.#ownKey, this.key),
      last?.drain(),
      outbox && (() => outbox.list()),
    ).then((unsent) => {
      if (keepRows && unsent) this.#heldUnsent = unsent;
    });
    this.#outbox = undefined;
    this.#outboxOpening = undefined;
    this.#outboxStarting = undefined;
    this.#closeActiveCollections(keepRows);
    for (const unsub of this.#baseUnsubs) unsub();
    this.#baseUnsubs = [];
    this.#unwatchRemote();
    this.sessions.close(keepRows);
    this.projects.close(keepRows);
    this.requests.close(keepRows);
    this.connections.close(keepRows);
    this.#waitingByRequest.clear();
    if (!keepRows) this.#waitingCounts.clear();
    this.#waitingListeners.clear();
    this.#waitingChangeListeners.clear();
    this.connection.close();
    this.remote.close();
  }
}
