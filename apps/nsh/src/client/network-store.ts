import type { Client } from "@openvandra/keywire";
import type { Remote, State } from "@openvandra/keywire/state";
import type { Route } from "../../../web/src/sessions/network.ts";
import type { Decoding } from "./decoding.ts";
import { NodeStore, type NodeStoreOptions } from "./node-store.ts";
import { STORING, within } from "./outbox-storing.ts";

export interface RosterOwnerEntry {
  key: string;
  noiseKey: Uint8Array<ArrayBuffer>;
  resourceId: string;
  name: string;
  os: string;
  relays: readonly string[];
}

export interface PeerLinkInfo {
  key: string;
  rtt?: number;
  route?: Route;
}

export interface NetworkStoreOptions {
  state: State;
  transport: Client;
  decoding: Decoding;
  networkId: string;
  networkName: string;
  ownKey: string;
  activeGraceMs?: number;
  /** The same Network on the connection before, closed with its rows kept. */
  held?: NetworkStore;
  onActiveData?: (node: NodeStore, kind: string) => void;
  onBaseData?: (
    node: NodeStore,
    kind: "sessions" | "projects" | "requests" | "connections",
  ) => void;
  onConnectionChange?: (node: NodeStore, changed: ReadonlySet<string>) => void;
  onOutboxChange?: (node: NodeStore) => void;
  recoverRemoved?: NodeStoreOptions["recoverRemoved"];
  onOutboxError?: (node: NodeStore, error: unknown) => void;
  onNodeRemoved?: (node: NodeStore) => void;
  onSessionsRemoved?: (node: NodeStore, ids: readonly string[]) => void;
}

/**
 * Single Network container holding one keywire State + Client and all resident
 * NodeStores. Switching Nodes only moves the activeNodeId pointer; State,
 * Client, and per-node base mirrors stay alive across switches.
 */
export class NetworkStore {
  readonly state: State;
  readonly transport: Client;
  readonly networkId: string;
  readonly ownKey: string;
  networkName: string;

  #decoding: Decoding;
  #activeGraceMs?: number;
  #nodes = new Map<string, NodeStore>();
  #nodeUnsubs = new Map<string, () => void>();
  #nodeKeys: string[] = [];
  #activeNodeId = "";
  #away = new Set<string>();
  #closed = false;
  #held?: NetworkStore;

  #activeListeners = new Set<(node: NodeStore | undefined) => void>();
  #orderListeners = new Set<(keys: readonly string[]) => void>();
  #runningListeners = new Set<(total: number) => void>();
  #lastTotalRunning = 0;

  #opts: Omit<NetworkStoreOptions, "held">;

  constructor(opts: NetworkStoreOptions) {
    // Not kept among them: each connection would keep the one before it.
    const { held, ...rest } = opts;
    this.#opts = rest;
    this.#held = held;
    this.state = opts.state;
    this.transport = opts.transport;
    this.#decoding = opts.decoding;
    this.networkId = opts.networkId;
    this.networkName = opts.networkName;
    this.ownKey = opts.ownKey;
    this.#activeGraceMs = opts.activeGraceMs;
  }

  get closed(): boolean {
    return this.#closed;
  }

  get activeNodeId(): string {
    return this.#activeNodeId;
  }

  get nodeKeys(): readonly string[] {
    return this.#nodeKeys;
  }

  get nodes(): ReadonlyMap<string, NodeStore> {
    return this.#nodes;
  }

  node(key: string): NodeStore | undefined {
    return this.#nodes.get(key);
  }

  activeNode(): NodeStore | undefined {
    return this.#activeNodeId ? this.#nodes.get(this.#activeNodeId) : undefined;
  }

  totalRunning(): number {
    let total = 0;
    for (const node of this.#nodes.values()) total += node.sessions.count("running");
    return total;
  }

  watchActiveNode(fn: (node: NodeStore | undefined) => void, emitInitial = false): () => void {
    this.#activeListeners.add(fn);
    if (emitInitial) fn(this.activeNode());
    return () => {
      this.#activeListeners.delete(fn);
    };
  }

  watchNodeOrder(fn: (keys: readonly string[]) => void, emitInitial = false): () => void {
    this.#orderListeners.add(fn);
    if (emitInitial) fn(this.#nodeKeys);
    return () => {
      this.#orderListeners.delete(fn);
    };
  }

  watchTotalRunning(fn: (total: number) => void, emitInitial = false): () => void {
    this.#runningListeners.add(fn);
    if (emitInitial) fn(this.totalRunning());
    return () => {
      this.#runningListeners.delete(fn);
    };
  }

  /**
   * Reconciles the roster: creates NodeStores for new owners, updates metadata
   * in place for existing owners, and closes + removes revoked/removed/conflicted
   * owners (always calling remote.close()).
   */
  syncRoster(
    owners: readonly RosterOwnerEntry[],
    preferredActiveKey?: string,
    networkName?: string,
  ): { orderChanged: boolean; activeChanged: boolean; removedKeys: string[] } {
    if (this.#closed) return { orderChanged: false, activeChanged: false, removedKeys: [] };
    if (networkName !== undefined) this.networkName = networkName;

    const wanted = new Set(owners.map((entry) => entry.key));
    const removedKeys: string[] = [];

    for (const [key, node] of [...this.#nodes]) {
      if (wanted.has(key)) continue;
      removedKeys.push(key);
      this.#nodeUnsubs.get(key)?.();
      this.#nodeUnsubs.delete(key);
      this.#nodes.delete(key);
      this.#away.delete(key);
      node.close();
      this.#opts.onNodeRemoved?.(node);
    }

    for (const entry of owners) {
      const existing = this.#nodes.get(entry.key);
      if (existing) {
        existing.updateRosterMeta(entry);
        continue;
      }
      const remote: Remote = this.state.node(entry.noiseKey);
      const node = new NodeStore({
        key: entry.key,
        noiseKey: entry.noiseKey,
        resourceId: entry.resourceId,
        name: entry.name,
        os: entry.os,
        relays: entry.relays,
        remote,
        decoding: this.#decoding,
        ownKey: this.ownKey,
        initiallyDisconnected: this.#away.has(entry.key),
        activeGraceMs: this.#activeGraceMs,
        held: this.#held?.node(entry.key),
        onActiveData: this.#opts.onActiveData,
        onBaseData: this.#opts.onBaseData,
        onOutboxChange: this.#opts.onOutboxChange,
        recoverRemoved: this.#opts.recoverRemoved,
        onOutboxError: this.#opts.onOutboxError,
      });
      const unsubConn = node.connection.watchAny((changed) => {
        if (changed.has("connection")) {
          if (node.connection.connection === "disconnected") this.#away.add(node.key);
          else if (node.connection.connection === "connected") this.#away.delete(node.key);
        }
        this.#opts.onConnectionChange?.(node, changed);
      });
      const unsubRun = node.sessions.watchCount("running", () => this.#emitTotalRunning());
      const unsubSess = node.sessions.watchChangedIds((ids) => {
        const removed = ids.filter((id) => !node.sessions.get(id));
        if (removed.length > 0) this.#opts.onSessionsRemoved?.(node, removed);
      });
      this.#nodeUnsubs.set(entry.key, () => {
        unsubConn();
        unsubRun();
        unsubSess();
      });
      this.#nodes.set(entry.key, node);
    }

    this.#held = undefined;

    const nextKeys = owners.map((entry) => entry.key);
    const orderChanged =
      nextKeys.length !== this.#nodeKeys.length ||
      nextKeys.some((key, index) => this.#nodeKeys[index] !== key);
    if (orderChanged) {
      this.#nodeKeys = nextKeys;
    }

    let nextActive = this.#activeNodeId;
    if (!nextActive && preferredActiveKey && this.#nodes.has(preferredActiveKey)) {
      nextActive = preferredActiveKey;
    }
    if (!nextActive || !this.#nodes.has(nextActive)) {
      nextActive = nextKeys[0] ?? "";
    }

    let activeChanged = false;
    if (nextActive !== this.#activeNodeId) {
      this.#switchActive(nextActive);
      activeChanged = true;
    } else if (nextActive) {
      const current = this.#nodes.get(nextActive);
      if (current && !current.active) current.activate();
    }

    if (orderChanged) {
      for (const fn of [...this.#orderListeners]) fn(this.#nodeKeys);
    }
    this.#emitTotalRunning();

    return { orderChanged, activeChanged, removedKeys };
  }

  /**
   * Switches the active Node pointer without tearing down State, Client,
   * or any Node's base collections.
   */
  selectNode(key: string): NodeStore {
    if (this.#closed) throw new Error("The Network is closed.");
    const target = this.#nodes.get(key);
    if (!target || target.closed || !target.inRoster) {
      throw new Error("This Node is no longer in the Network.");
    }
    if (key === this.#activeNodeId) return target;
    this.#switchActive(key);
    return target;
  }

  #switchActive(nextKey: string): void {
    const prev = this.activeNode();
    if (prev && !prev.closed) {
      prev.deactivate();
    }
    this.#activeNodeId = nextKey;
    const next = this.activeNode();
    if (next && !next.closed) {
      next.activate();
    }
    for (const fn of [...this.#activeListeners]) fn(next);
  }

  /** Updates per-peer rtt and route with field-level equality suppression. */
  updatePeers(peers: readonly PeerLinkInfo[]): void {
    if (this.#closed) return;
    const byKey = new Map<string, PeerLinkInfo>();
    for (const peer of peers) byKey.set(peer.key, peer);
    for (const [key, node] of this.#nodes) {
      const peer = byKey.get(key);
      node.connection.set({
        rtt: peer?.rtt,
        route: peer?.route,
      });
    }
  }

  #emitTotalRunning(): void {
    const next = this.totalRunning();
    if (next === this.#lastTotalRunning) return;
    this.#lastTotalRunning = next;
    for (const fn of [...this.#runningListeners]) fn(next);
  }

  /**
   * Disconnects for good. keepRows leaves the Nodes readable, never writable,
   * and waits a while for their messages to be stored, so that what they say
   * is unsent is what the next connection reads.
   */
  async close(keepRows = false): Promise<void> {
    if (this.#closed) return;
    this.#closed = true;
    this.#held = undefined;
    const nodes = [...this.#nodes.values()];
    if (!keepRows) {
      this.#activeNodeId = "";
      this.#nodeKeys = [];
    }
    for (const unsub of this.#nodeUnsubs.values()) unsub();
    this.#nodeUnsubs.clear();
    for (const node of nodes) node.close(keepRows);
    if (!keepRows) this.#nodes.clear();
    this.#away.clear();
    this.#activeListeners.clear();
    this.#orderListeners.clear();
    this.#runningListeners.clear();
    this.transport.close();
    await this.state.close();
    // Past that the next connection waits itself, and says so.
    if (keepRows)
      await within(Promise.all(nodes.map((node) => node.stored)), STORING).catch(() => {});
  }
}
