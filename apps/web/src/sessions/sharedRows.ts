import { decodeShared, SHARED, type Shared } from "@vandra/app";
import type { NodeClient } from "../node/nodes.ts";
import { type SharedMirror as Mirror, streamsOf } from "../node/streams.ts";
import type { GuestConnections } from "./guestConnection.ts";
import { shareId } from "./guestModel.ts";
import { forgetSharedEdits } from "./translationEdits.ts";

export interface SharedRow {
  id: string;
  shared: Shared;
  nodes: string[];
  // Unopened shares have no reachability evidence yet.
  state: "reachable" | "offline" | "unknown" | "ended";
}

// A plain external store, usable by the Sharing page without opening shares.
export class SharedRows {
  #mirrors = new Map<string, Mirror>();
  #snapshot: SharedRow[] = [];
  #listeners = new Set<() => void>();
  #unwatch: () => void;
  constructor(guests: GuestConnections) {
    this.#unwatch = guests.subscribe(() => this.#emit(guests));
    this.guests = guests;
  }
  private readonly guests: GuestConnections;
  get synced() {
    return this.#mirrors.size > 0 && [...this.#mirrors.values()].every((mirror) => mirror.synced);
  }
  snapshot = () => this.#snapshot;
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  };
  update(nodes: NodeClient[]) {
    const keys = new Set(nodes.map((n) => n.entry.key));
    for (const [key, mirror] of this.#mirrors)
      if (!keys.has(key)) {
        mirror.close();
        this.#mirrors.delete(key);
      }
    for (const { entry, client } of nodes)
      if (!this.#mirrors.has(entry.key))
        this.#mirrors.set(
          entry.key,
          streamsOf(client).mirror(SHARED, ({ removed }) => this.#emit(this.guests, removed)),
        );
    this.#emit(this.guests);
  }
  close() {
    this.#unwatch();
    for (const mirror of this.#mirrors.values()) mirror.close();
    this.#mirrors.clear();
    this.#listeners.clear();
  }
  #emit(guests: GuestConnections, removed?: readonly string[]) {
    const rows = new Map<string, SharedRow>();
    for (const [node, mirror] of this.#mirrors)
      for (const row of mirror.rows()) {
        const shared = decodeShared(row.data);
        if (shared.id.length !== 16 || !shared.reach || !shared.grant) continue;
        const id = shareId(shared.id);
        const previous = rows.get(id);
        if (previous) {
          previous.nodes.push(node);
          if (shared.addedMs > previous.shared.addedMs) previous.shared = shared;
          continue;
        }
        const state = guests.state(id);
        rows.set(id, {
          id,
          shared,
          nodes: [node],
          state:
            (shared.grant.expiresMs !== 0n && shared.grant.expiresMs <= BigInt(Date.now())) ||
            state === "ended"
              ? "ended"
              : state === "connected"
                ? "reachable"
                : state
                  ? "offline"
                  : "unknown",
        });
      }
    // A missing mirror can be temporary. Only explicit removals end a share.
    if (removed?.length) {
      for (const row of this.#snapshot) {
        if (removed.includes(row.id) && !rows.has(row.id)) forgetSharedEdits(row.shared);
      }
    }
    this.#snapshot = [...rows.values()].sort(
      (a, b) => Number(b.shared.addedMs - a.shared.addedMs) || a.id.localeCompare(b.id),
    );
    for (const listener of this.#listeners) listener();
  }
}
