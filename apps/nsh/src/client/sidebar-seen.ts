import { type Session, SessionState, TurnStatus } from "@vandra/app";
import { Storage } from "nsh";
import { replacements } from "./list-updates.ts";
import type { SidebarNode } from "./sidebar-catalog.ts";
import { STORE_TIMEOUT_MS, within } from "./timeout.ts";

export interface SeenStorage {
  read(): Promise<string | null>;
  write(value: string): Promise<void>;
}

export interface SeenChange {
  readonly version: number;
  readonly network: string;
  readonly node: string;
  readonly ids: ReadonlySet<string>;
}

type Marks = Map<string, number>;
type Machine = {
  upto: number;
  unread: Marks;
  failed: Marks;
  sessions?: readonly Session[];
  byId: Map<string, Session>;
  viewed?: Marks | undefined;
};
const MAX_MARKS = 200;
const MAX_MACHINES = 24;
// 24 full records with 26-character IDs and millisecond times take about 424 KiB.
const MAX_BYTES = 512 * 1024;
export const machineKey = (network: string, node: string) => `${network}/${node}`;

function trim(marks: Marks): boolean {
  if (marks.size <= MAX_MARKS) return false;
  const sorted = [...marks].sort((left, right) => left[1] - right[1]);
  for (const [id] of sorted.slice(0, -MAX_MARKS)) marks.delete(id);
  return true;
}

function pairs(raw: unknown): Marks {
  const marks: Marks = new Map();
  if (!Array.isArray(raw)) return marks;
  for (const entry of raw) {
    if (!Array.isArray(entry) || entry.length !== 2) continue;
    const [id, time] = entry;
    if (typeof id === "string" && Number.isSafeInteger(time) && time >= 0) marks.set(id, time);
  }
  return marks;
}

function decode(raw: string | null) {
  const machines = new Map<string, Machine>();
  if (!raw || raw.length > MAX_BYTES || new TextEncoder().encode(raw).length > MAX_BYTES)
    return machines;
  try {
    const data = JSON.parse(raw);
    if (!data || typeof data !== "object" || Array.isArray(data)) return machines;
    for (const [key, value] of Object.entries(data)) {
      if (!key.includes("/") || !value || typeof value !== "object") continue;
      const { upto, unread, failed } = value as Record<string, unknown>;
      if (typeof upto !== "number" || !Number.isSafeInteger(upto) || upto < 0) continue;
      machines.set(key, { upto, unread: pairs(unread), failed: pairs(failed), byId: new Map() });
    }
  } catch {
    return machines;
  }
  return machines;
}

function update(machine: Machine, sessions: readonly Session[], selected?: string, viewed?: Marks) {
  const { unread, failed, upto, byId } = machine;
  const changes = machine.sessions && replacements(machine.sessions, sessions);
  const incremental = changes?.every(({ before, after }) => before.id === after.id);
  const rows = incremental
    ? changes!.map(({ after }) => after)
    : [...sessions].sort((left, right) => Number(left.stoppedMs - right.stoppedMs));
  const ids = new Set<string>();
  if (!incremental) machine.byId = new Map();
  machine.sessions = sessions;
  if (incremental && selected && !rows.some((row) => row.id === selected)) {
    const current = byId.get(selected);
    if (current) rows.push(current);
  }
  for (const session of rows) {
    const { id, state, lastTurn, unlisted } = session;
    const stop = Number(session.stoppedMs);
    const before = byId.get(id);
    machine.byId.set(id, session);
    machine.upto = Math.max(machine.upto, stop);
    const running = state === SessionState.RUNNING || state === SessionState.CANCELLING;
    const failure = lastTurn?.status === TurnStatus.FAILED;
    const open = selected === id && !unlisted;
    // An archived reply is handled too: restoring the row before the stored
    // marks arrive must not make it new again.
    if (open || unlisted) machine.viewed?.set(id, stop);
    const oldFailure = failed.get(id);
    const oldUnread = unread.get(id);
    if (unlisted || running || !failure || (oldFailure !== undefined && stop > oldFailure))
      failed.delete(id);
    if (open && failure && !running) failed.set(id, stop);
    if (
      unlisted ||
      running ||
      failure ||
      lastTurn?.status === TurnStatus.CANCELLED ||
      open ||
      (viewed?.get(id) ?? -1) >= stop
    ) {
      unread.delete(id);
    } else if (
      (stop > upto || (before && session.stoppedMs > before.stoppedMs)) &&
      (lastTurn?.status === TurnStatus.COMPLETED || lastTurn?.status === TurnStatus.INTERRUPTED)
    ) {
      unread.set(id, stop);
    }
    if (oldFailure !== failed.get(id) || oldUnread !== unread.get(id)) ids.add(id);
  }
  if (!incremental) {
    for (const marks of [unread, failed]) {
      for (const id of marks.keys()) {
        if (machine.byId.has(id)) continue;
        marks.delete(id);
        ids.add(id);
      }
    }
  }
  const evicted = trim(unread);
  return { ids, evicted: trim(failed) || evicted };
}

export class SidebarSeenStore {
  #machines = new Map<string, Machine>();
  #visible = new Set<string>();
  #pending: ((disk: Map<string, Machine>) => void)[] = [];
  #reading: Promise<void> | undefined;
  #ready: boolean;
  #dirty = false;
  #timer?: ReturnType<typeof setTimeout>;
  #due: number | undefined;
  #tail = Promise.resolve();
  #queued: Promise<void> | undefined;
  #closing?: Promise<void>;
  #closed = false;
  #listeners = new Set<() => void>();
  version = 0;
  lastChange: SeenChange | undefined;
  readonly loaded: Promise<void>;

  constructor(
    private storage?: SeenStorage,
    private now = Date.now,
  ) {
    this.#ready = !storage;
    this.loaded = storage ? this.#read() : Promise.resolve();
  }

  watch(listener: () => void) {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  }

  #notify(delta?: Omit<SeenChange, "version">) {
    this.version++;
    this.lastChange = delta && { ...delta, version: this.version };
    for (const listener of [...this.#listeners]) listener();
  }

  machine(network: string, node: string) {
    const record = this.#machines.get(machineKey(network, node));
    if (!record) return;
    const { upto, unread, failed } = record;
    return { upto, unread, failed };
  }

  isUnread(network: string, node: string, session: string) {
    return this.#machines.get(machineKey(network, node))?.unread.has(session) ?? false;
  }

  isFailedSeen(network: string, node: string, session: string, stoppedMs: number) {
    const seen = this.#machines.get(machineKey(network, node))?.failed.get(session);
    return seen !== undefined && seen >= stoppedMs;
  }

  sync(
    nodes: readonly SidebarNode[],
    here: string,
    selected: string | undefined,
    network: string,
    active = true,
  ) {
    if (!network || this.#closing) return;
    // A Node still waiting for its first full list must not hold a place.
    const keys = nodes
      .filter((node) => node.sessionsReady !== false)
      .map((node) => machineKey(network, node.key));
    this.#visible = new Set(
      nodes.map((node) => machineKey(network, node.key)).filter((key) => this.#machines.has(key)),
    );
    for (const key of keys) {
      if (this.#visible.size === MAX_MACHINES) break;
      this.#visible.add(key);
    }
    let delta: Omit<SeenChange, "version"> | undefined;
    let bulk = false;
    for (const node of nodes) {
      const key = machineKey(network, node.key);
      let machine = this.#machines.get(key);
      const sessions = node.sessionsReady === false ? machine?.sessions : node.sessions;
      if (!sessions || !this.#visible.has(key)) continue;
      const previous = machine?.upto;
      if (!machine) {
        let upto = 0;
        for (const row of sessions) upto = Math.max(upto, Number(row.stoppedMs));
        machine = { upto, unread: new Map(), failed: new Map(), byId: new Map() };
        if (!this.#ready) machine.viewed = new Map();
        this.#machines.set(key, machine);
      }
      const prefix = node.key === here ? "" : `${node.key}:`;
      const open =
        active && selected?.startsWith(prefix) ? selected.slice(prefix.length) : undefined;
      const { ids, evicted } = update(machine, sessions, open);
      if (ids.size || previous !== machine.upto) this.#schedule();
      if (evicted || ids.size > 64 || (ids.size && delta)) bulk = true;
      if (ids.size) delta = { network, node: node.key, ids };
    }
    if (this.#limit() || bulk) this.#notify();
    else if (delta) this.#notify(delta);
  }

  #limit() {
    const excess = this.#machines.size - MAX_MACHINES;
    if (excess <= 0) return false;
    const oldest = [...this.#machines]
      .filter(([key]) => !this.#visible.has(key))
      .sort((left, right) => left[1].upto - right[1].upto);
    for (const [key] of oldest.slice(0, excess)) this.#machines.delete(key);
    this.#schedule();
    return true;
  }

  delete(network: string, node: string, session: string) {
    if (!network || this.#closing) return;
    const key = machineKey(network, node);
    const remove = (machines: Map<string, Machine>) => {
      const record = machines.get(key);
      if (!record) return false;
      record.byId.delete(session);
      record.viewed?.delete(session);
      const unread = record.unread.delete(session);
      return record.failed.delete(session) || unread;
    };
    if (!this.#ready) this.#pending.push(remove);
    const changed = remove(this.#machines);
    if (changed || !this.#ready) this.#schedule();
    if (changed) this.#notify({ network, node, ids: new Set([session]) });
  }

  clearNode(network: string, node: string) {
    const key = machineKey(network, node);
    this.#remove((candidate) => candidate === key);
  }

  pruneNodes(network: string, present: ReadonlySet<string>) {
    const prefix = `${network}/`;
    const allowed = new Set(present);
    this.#remove((key) => key.startsWith(prefix) && !allowed.has(key.slice(prefix.length)));
  }

  clearOtherNetworks(network: string) {
    this.#remove((key) => !key.startsWith(`${network}/`));
  }

  #remove(matches: (key: string) => boolean) {
    if (this.#closing) return;
    const remove = (machines: Map<string, Machine>) => {
      for (const key of machines.keys()) if (matches(key)) machines.delete(key);
    };
    if (!this.#ready) this.#pending.push(remove);
    const size = this.#machines.size;
    remove(this.#machines);
    if (!this.#ready || size !== this.#machines.size || this.#dirty) {
      this.#dirty = true;
      void this.flush();
    }
    if (size !== this.#machines.size) this.#notify();
  }

  #read() {
    this.#reading ??= this.#load().finally(() => {
      this.#reading = undefined;
    });
    return this.#reading;
  }

  async #load() {
    let raw: string | null;
    try {
      raw = await this.storage!.read();
    } catch {
      return;
    }
    if (this.#ready || this.#closed) return;
    const disk = decode(raw);
    this.#ready = true;
    for (const remove of this.#pending) remove(disk);
    this.#pending = [];
    for (const [key, record] of disk) {
      const local = this.#machines.get(key);
      if (local?.sessions) {
        for (const id of local.viewed?.keys() ?? []) record.failed.delete(id);
        for (const [id, time] of local.unread) record.unread.set(id, time);
        for (const [id, time] of local.failed) record.failed.set(id, time);
        update(record, local.sessions, undefined, local.viewed);
      } else {
        for (const marks of [record.unread, record.failed]) if (trim(marks)) this.#schedule();
      }
      this.#machines.set(key, record);
    }
    for (const record of this.#machines.values()) record.viewed = undefined;
    this.#limit();
    this.#notify();
  }

  #schedule() {
    if (!this.storage || this.#closing) return;
    this.#dirty = true;
    const now = this.now();
    this.#due ??= now + 2000;
    clearTimeout(this.#timer);
    this.#timer = setTimeout(() => void this.flush(), Math.max(0, Math.min(300, this.#due - now)));
  }

  clear() {
    if (this.#closing) return this.#closing;
    this.#ready = true;
    this.#pending = [];
    this.#machines.clear();
    this.#visible.clear();
    clearTimeout(this.#timer);
    this.#due = undefined;
    this.#dirty = false;
    const writing = this.#enqueue(true);
    this.#notify();
    return writing;
  }

  async flush(): Promise<void> {
    clearTimeout(this.#timer);
    this.#due = undefined;
    if (!this.storage || !this.#dirty || this.#closed) return this.#tail;
    if (!this.#ready) await this.#read();
    if (!this.#ready || !this.#dirty || this.#closed) return this.#tail;
    return this.#enqueue(false);
  }

  #enqueue(empty: boolean) {
    if (!this.storage || (!empty && this.#queued)) return this.#tail;
    const writing: Promise<void> = this.#tail.then(async () => {
      if (this.#closed || (!empty && this.#queued !== writing)) return;
      if (!empty || !this.#machines.size) this.#dirty = false;
      if (!empty) {
        clearTimeout(this.#timer);
        this.#due = undefined;
        this.#queued = undefined;
      }
      try {
        const data: Record<string, unknown> = {};
        if (!empty) {
          for (const [key, { upto, unread, failed }] of this.#machines)
            data[key] = { upto, unread: [...unread], failed: [...failed] };
        }
        await this.storage!.write(JSON.stringify(data));
      } catch {
        this.#dirty = true;
      }
    });
    this.#queued = empty ? undefined : writing;
    this.#tail = writing;
    return writing;
  }

  close() {
    this.#closing ??= within(this.flush(), { ms: STORE_TIMEOUT_MS })
      .catch(() => {})
      .finally(() => {
        this.#closed = true;
        this.#listeners.clear();
        this.#machines.clear();
        this.#pending = [];
      });
    return this.#closing;
  }
}

export function storedSidebarSeen(account: string): SidebarSeenStore {
  const key = `native-sidebar-seen:${account}`;
  return new SidebarSeenStore({
    read: () => Storage.getItem(key),
    write: (value) => Storage.setItem(key, value),
  });
}
