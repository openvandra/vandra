import { decodeSession, SESSIONS, type Session } from "@vandra/app";
import type { BridgePeer } from "./bridges.ts";
import { type DecodedRows, type Decoder, Decoding } from "./decoding.ts";
import type { NetworkStore } from "./network-store.ts";

export type MentionNode = { id: string; name: string; sessions: Session[] };

/**
 * Provides cross-machine session mention candidates.
 *
 * When attached to a NetworkStore, reads directly from each NodeStore's
 * resident SESSIONS CollectionStore without opening duplicate mirrors.
 * Legacy attach(peers) remains supported for standalone unit tests.
 */
export class NativeMentions {
  nodes: MentionNode[] = [];
  #peers?: () => Promise<BridgePeer[]>;
  #network?: NetworkStore;
  #networkUnsubs: (() => void)[] = [];
  #mirrors: DecodedRows<Session>[] = [];
  #generation = 0;
  #active = false;
  #listeners = new Set<(nodes: MentionNode[]) => void>();
  constructor(private decoding: Decoder = new Decoding()) {}

  watch(fn: (nodes: MentionNode[]) => void) {
    this.#listeners.add(fn);
    fn(this.nodes);
    return () => {
      this.#listeners.delete(fn);
    };
  }

  #publish(nodes: MentionNode[]) {
    this.nodes = nodes;
    for (const fn of this.#listeners) fn(nodes);
  }

  attachNetwork(network?: NetworkStore) {
    this.close();
    this.#peers = undefined;
    this.#network = network;
  }

  attach(peers?: () => Promise<BridgePeer[]>) {
    this.close();
    this.#network = undefined;
    this.#peers = peers;
  }

  close() {
    this.#generation++;
    this.#active = false;
    for (const unsub of this.#networkUnsubs) unsub();
    this.#networkUnsubs = [];
    for (const mirror of this.#mirrors) mirror.close();
    this.#mirrors = [];
    this.#publish([]);
  }

  #syncFromNetwork() {
    const network = this.#network;
    if (!network || !this.#active) return;
    const next: MentionNode[] = [];
    for (const key of network.nodeKeys) {
      const node = network.node(key);
      if (!node || node.closed) continue;
      next.push({
        id: node.connection.resourceId,
        name: node.connection.name || "Node",
        sessions: node.sessions.list.filter((session) => !session.unlisted),
      });
    }
    this.#publish(next);
  }

  #bindNetworkSubscriptions() {
    for (const unsub of this.#networkUnsubs) unsub();
    this.#networkUnsubs = [];
    const network = this.#network;
    if (!network || !this.#active) return;
    this.#networkUnsubs.push(
      network.watchNodeOrder(() => {
        this.#bindNetworkSubscriptions();
        this.#syncFromNetwork();
      }),
    );
    for (const key of network.nodeKeys) {
      const node = network.node(key);
      if (!node || node.closed) continue;
      this.#networkUnsubs.push(
        node.sessions.watchList(() => this.#syncFromNetwork()),
        node.connection.watchField("name", () => this.#syncFromNetwork()),
      );
    }
  }

  async open() {
    if (this.#active) return;
    if (this.#network) {
      this.#active = true;
      this.#bindNetworkSubscriptions();
      this.#syncFromNetwork();
      return;
    }
    if (!this.#peers) return;
    this.#active = true;
    const generation = this.#generation;
    try {
      const peers = await this.#peers();
      if (generation !== this.#generation) return;
      for (const peer of peers) {
        this.#mirrors.push(
          this.decoding.follow(peer.remote, SESSIONS, decodeSession, ({ list }) => {
            if (generation !== this.#generation) return;
            this.#publish([
              ...this.nodes.filter((node) => node.id !== peer.id),
              {
                id: peer.id,
                name: peer.name,
                sessions: list.filter((session) => !session.unlisted),
              },
            ]);
          }),
        );
      }
    } catch {
      if (generation === this.#generation) this.close();
    }
  }
}
