import type { Route } from "../../../web/src/sessions/network.ts";

// How long a machine may take to answer before it counts as away.
const PATIENCE_MS = 10_000;

export type ConnectionPhase = "connecting" | "connected" | "disconnected";

export interface NodeConnectionFields {
  connected: boolean;
  connection: ConnectionPhase;
  route: Route | undefined;
  rtt: number | undefined;
  name: string;
  os: string;
  relays: readonly string[];
  resourceId: string;
  error: string;
}

function sameRoute(a: Route | undefined, b: Route | undefined): boolean {
  if (a === b) return true;
  if (!a || !b || a.kind !== b.kind) return false;
  if (a.kind === "relayed" && b.kind === "relayed") return a.relay === b.relay;
  if (a.kind === "forwarded" && b.kind === "forwarded") return a.through === b.through;
  return true;
}

function sameStrings(a: readonly string[], b: readonly string[]): boolean {
  if (a === b) return true;
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function sameField<K extends keyof NodeConnectionFields>(
  field: K,
  a: NodeConnectionFields[K],
  b: NodeConnectionFields[K],
): boolean {
  if (field === "route") return sameRoute(a as Route | undefined, b as Route | undefined);
  if (field === "relays") return sameStrings(a as readonly string[], b as readonly string[]);
  return Object.is(a, b);
}

/**
 * Per-node connection and metadata state with field-level subscriptions
 * and equality suppression (PRINCIPLE.md rules 1, 4, 7).
 */
export class NodeConnectionState {
  #fields: NodeConnectionFields;
  #listeners = new Map<keyof NodeConnectionFields, Set<(value: never) => void>>();
  #anyListeners = new Set<(changed: ReadonlySet<keyof NodeConnectionFields>) => void>();
  #waitingTimer?: ReturnType<typeof setTimeout>;
  #everConnected = false;
  #closed = false;

  notifyCount = 0;

  constructor(initial: {
    name: string;
    os: string;
    relays: readonly string[];
    resourceId: string;
    initiallyDisconnected?: boolean;
  }) {
    this.#fields = {
      connected: false,
      connection: initial.initiallyDisconnected ? "disconnected" : "connecting",
      route: undefined,
      rtt: undefined,
      name: initial.name,
      os: initial.os,
      relays: initial.relays,
      resourceId: initial.resourceId,
      error: "",
    };
    if (this.#fields.connection === "connecting") {
      this.#waitingTimer = setTimeout(() => {
        this.#waitingTimer = undefined;
        if (!this.#closed && !this.#fields.connected) {
          this.set({ connection: "disconnected" });
        }
      }, PATIENCE_MS);
    }
  }

  get connected(): boolean {
    return this.#fields.connected;
  }
  get connection(): ConnectionPhase {
    return this.#fields.connection;
  }
  get route(): Route | undefined {
    return this.#fields.route;
  }
  get rtt(): number | undefined {
    return this.#fields.rtt;
  }
  get name(): string {
    return this.#fields.name;
  }
  get os(): string {
    return this.#fields.os;
  }
  get relays(): readonly string[] {
    return this.#fields.relays;
  }
  get resourceId(): string {
    return this.#fields.resourceId;
  }
  get error(): string {
    return this.#fields.error;
  }

  /** Updates connection state from keywire Remote.watch. */
  setRemoteState(state: string): void {
    if (this.#closed) return;
    if (state === "connected") {
      this.#everConnected = true;
      clearTimeout(this.#waitingTimer);
      this.#waitingTimer = undefined;
      this.set({ connected: true, connection: "connected", error: "" });
    } else {
      const nextPhase: ConnectionPhase =
        this.#everConnected || this.#fields.connection === "disconnected"
          ? "disconnected"
          : "connecting";
      this.set({ connected: false, connection: nextPhase });
    }
  }

  set(partial: Partial<NodeConnectionFields>): boolean {
    if (this.#closed) return false;
    const changed = new Set<keyof NodeConnectionFields>();
    for (const key of Object.keys(partial) as (keyof NodeConnectionFields)[]) {
      const next = partial[key];
      if (sameField(key, this.#fields[key], next as never)) continue;
      (this.#fields as unknown as Record<string, unknown>)[key] = next;
      changed.add(key);
    }
    if (changed.size === 0) return false;
    for (const key of changed) {
      const set = this.#listeners.get(key);
      if (!set || set.size === 0) continue;
      const value = this.#fields[key];
      for (const fn of [...set]) {
        this.notifyCount++;
        (fn as (v: unknown) => void)(value);
      }
    }
    if (this.#anyListeners.size > 0) {
      for (const fn of [...this.#anyListeners]) fn(changed);
    }
    return true;
  }

  watchField<K extends keyof NodeConnectionFields>(
    field: K,
    fn: (value: NodeConnectionFields[K]) => void,
    emitInitial = false,
  ): () => void {
    let set = this.#listeners.get(field);
    if (!set) {
      set = new Set();
      this.#listeners.set(field, set);
    }
    set.add(fn as (value: never) => void);
    if (emitInitial) fn(this.#fields[field]);
    return () => {
      set.delete(fn as (value: never) => void);
      if (set.size === 0) this.#listeners.delete(field);
    };
  }

  watchAny(fn: (changed: ReadonlySet<keyof NodeConnectionFields>) => void): () => void {
    this.#anyListeners.add(fn);
    return () => {
      this.#anyListeners.delete(fn);
    };
  }

  close(): void {
    this.#closed = true;
    clearTimeout(this.#waitingTimer);
    this.#waitingTimer = undefined;
    this.#listeners.clear();
    this.#anyListeners.clear();
  }
}
