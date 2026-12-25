import type { NodePath, Owner, PeerState, Reaching } from "@openvandra/keywire";
import type { Remote, RemoteState } from "@openvandra/keywire/state";
import { ownerOS } from "../shared/ownerOS.ts";
import type { LostStanding } from "./connect.ts";
import type { Device } from "./device.ts";
import { Latency } from "./latency.ts";
import { type Network, openNetwork } from "./network.ts";

export interface NodeEntry {
  key: string;
  node?: string;
  name: string;
  os?: string;
  endpoints: string[];
  state: RemoteState;
  retries: number;
  lastSeen?: number;
  path: NodePath | undefined;
  via: string | undefined;
}
export interface NodeClient {
  entry: NodeEntry;
  client: Remote;
  latency: Latency;
}
export const nodeKey = (key: Uint8Array): string =>
  Array.from(key, (b) => b.toString(16).padStart(2, "0")).join("");

export function nodeEntries(owners: Owner[], device: Pick<Device, "node" | "url">) {
  const entry = nodeKey(device.node);
  return owners
    .filter((owner) => !owner.conflict)
    .sort(
      (a, b) =>
        Number(nodeKey(b.noiseKey) === entry) - Number(nodeKey(a.noiseKey) === entry) ||
        nodeKey(a.noiseKey).localeCompare(nodeKey(b.noiseKey)),
    )
    .slice(0, 32)
    .map((owner) => ({
      key: nodeKey(owner.noiseKey),
      node: nodeKey(owner.nodeId),
      name: owner.name || nodeKey(owner.noiseKey).slice(0, 12),
      os: ownerOS(owner),
      endpoints: [
        ...new Set([
          ...(nodeKey(owner.noiseKey) === entry ? [device.url] : []),
          ...owner.endpoints,
        ]),
      ],
    }));
}
interface Running extends NodeClient {
  unwatch: () => void;
}

// Nodes mirrors keywire's roster, connections and per-Node state clients.
export class Nodes {
  readonly entryKey: string;
  readonly latency = new Latency();
  readonly ready: Promise<void>;
  readonly #running = new Map<string, Running>();
  // This device's own last connection, independent of roster changes.
  readonly #seen = new Map<string, number>();
  #keys = new Set<string>();
  readonly #listeners = new Set<() => void>();
  readonly #unwatch: (() => void)[] = [];
  #snapshot: NodeClient[] = [];
  #network?: Network;
  #peers: PeerState[] = [];
  #reaching: Reaching[] = [];
  #closed = false;
  // keywire tells no watcher of a change to a round trip alone, so it is
  // read again each second.
  readonly #latencyTimer = setInterval(() => this.#refreshLatency(), 1000);

  constructor(
    private readonly device: Device,
    onStanding: (status: LostStanding) => void,
  ) {
    this.entryKey = nodeKey(device.node);
    this.ready = this.#open(onStanding);
  }
  async #open(onStanding: (status: LostStanding) => void): Promise<void> {
    const network = await openNetwork(this.device);
    if (this.#closed) {
      await network.close();
      return;
    }
    this.#network = network;
    this.#unwatch.push(this.device.watchRoster(() => this.update(this.device.roster.owners())));
    this.update(this.device.roster.owners());
    this.#unwatch.push(
      network.client.watch((peers, reaching) => {
        this.#peers = peers;
        this.#reaching = reaching;
        this.#emit();
      }),
    );
    const unwatch = this.device.watch(({ standing }) => {
      if (standing === "ok") return;
      this.close();
      onStanding(standing);
    });
    if (this.#closed) unwatch();
    else this.#unwatch.push(unwatch);
  }
  snapshot = (): NodeClient[] => this.#snapshot;
  networkName = (): string | undefined => this.device.roster.networkName();
  subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };
  update(owners: Owner[]): void {
    if (this.#closed || !this.#network) return;
    const entries = nodeEntries(owners, this.device);
    const keys = new Set(entries.map((entry) => entry.key));
    this.#keys = keys;
    this.#saveSeen();
    for (const [key, running] of this.#running) {
      if (keys.has(key)) continue;
      this.#running.delete(key);
      running.unwatch();
      running.client.close();
    }
    for (const entry of entries) {
      const running = this.#running.get(entry.key);
      if (running) {
        running.entry = { ...running.entry, ...entry };
        continue;
      }
      const client = this.#network.remote(
        Uint8Array.from(entry.key.match(/../g)!, (b) => Number.parseInt(b, 16)),
      );
      const lastSeen = this.#seen.get(entry.key);
      const added: Running = {
        entry: {
          ...entry,
          ...(lastSeen ? { lastSeen } : {}),
          state: client.state,
          retries: 0,
          path: undefined,
          via: undefined,
        },
        client,
        latency: this.latency,
        unwatch: () => {},
      };
      this.#running.set(entry.key, added);
      added.unwatch = client.watch((state) => {
        if (state === "connected" || added.entry.state === "connected") this.#remember(added);
        added.entry = { ...added.entry, state };
        this.#emit();
      });
    }
    this.#emit();
  }
  close(): void {
    if (this.#closed) return;
    this.#closed = true;
    clearInterval(this.#latencyTimer);
    for (const stop of this.#unwatch) stop();
    for (const running of this.#running.values()) running.unwatch();
    void this.#network?.close();
    this.#running.clear();
    this.#emit();
    this.#listeners.clear();
  }
  #remember(running: Running): void {
    const now = Date.now();
    this.#seen.set(running.entry.key, now);
    running.entry = { ...running.entry, lastSeen: now };
    this.#saveSeen();
  }
  #saveSeen(): void {
    for (const key of this.#seen.keys()) if (!this.#keys.has(key)) this.#seen.delete(key);
    try {
      // Another tab may have seen a machine more recently. Only the
      // current roster (at most 32 entries) can contribute to the file.
      const saved = localStorage.getItem("vandra.lastSeen");
      const previous = saved ? JSON.parse(saved) : {};
      for (const key of this.#keys) {
        const at = previous?.[key];
        if (typeof at === "number" && at > (this.#seen.get(key) ?? 0) && at <= Date.now())
          this.#seen.set(key, at);
      }
      const next = JSON.stringify(Object.fromEntries(this.#seen));
      if (next !== saved) localStorage.setItem("vandra.lastSeen", next);
    } catch {
      // Still available until this page closes.
    }
  }
  #refreshLatency(): void {
    if (!this.#network) return;
    const rtts = new Map(this.#network.client.peers().map((peer) => [nodeKey(peer.key), peer.rtt]));
    this.latency.set(new Map([...this.#running.keys()].map((key) => [key, rtts.get(key) ?? 0])));
  }
  #emit(): void {
    const peers = new Map(this.#peers.map((peer) => [nodeKey(peer.key), peer]));
    const reaching = new Map(this.#reaching.map((reach) => [nodeKey(reach.key), reach]));
    const rtts = new Map<string, number>();
    this.#snapshot = [...this.#running.values()].map((running) => {
      const peer = peers.get(running.entry.key);
      const via = peer?.via;
      running.entry = {
        ...running.entry,
        retries: reaching.get(running.entry.key)?.failures ?? 0,
        path: peer?.path,
        via:
          via &&
          ("relay" in via
            ? new URL(via.relay).host
            : this.#running.get(nodeKey(via.carrier))?.entry.name),
      };
      rtts.set(running.entry.key, peer?.rtt ?? 0);
      return { entry: running.entry, client: running.client, latency: this.latency };
    });
    this.latency.set(rtts);
    for (const listener of this.#listeners) listener();
  }
}
