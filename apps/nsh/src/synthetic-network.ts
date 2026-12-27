// Only the large Network's probe imports this. It stands in for keywire below
// the real client: the same rows, in pages as a Node sends them, with no
// sockets and no encryption. Every name and number is made up.

import { create, toBinary } from "@bufbuild/protobuf";
import type { KeptDevice } from "@openvandra/keywire/nodekit";
import type { MirrorCopy, Remote, Row, RowChanges, State } from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  HISTORY,
  HourUsageSchema,
  ItemSchema,
  LiveEntrySchema,
  liveLog,
  PastSessionSchema,
  PROJECTS,
  ProjectSchema,
  REQUESTS,
  RequestSchema,
  SESSIONS,
  type Session,
  SessionSchema,
  SessionState,
  SessionUsageSchema,
  TurnStatus,
  transcriptLog,
  USAGE,
  USAGE_HOURS,
  usageId,
} from "@vandra/app";

// What a Node sends in one batch, as keywire's defaults have it.
const pageRows = 1024;
const pageBytes = 256 * 1024;
const handshake = 60;

const agents = ["claude", "codex", "pi"];
const names = ["studio", "linux-box", "build-box", "laptop", "spare-box"];
const now = Date.now();
const long = "a longer title, as people write them, about what the change is for and why";
const key = (index: number, kind: number) =>
  Uint8Array.from({ length: 32 }, (_, i) => (i ? (index * 31 + i * 7 + kind) & 255 : index + 1));
const hex = (bytes: Uint8Array) =>
  Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
const sessionId = (node: number, index: number) =>
  `${node}abcdefghijklmnopqrs${String(index).padStart(6, "0")}`;

type Held = Map<string, Row>;

class Node {
  readonly collections = new Map<string, Held>();
  readonly mirrors = new Set<SyntheticMirror>();
  readonly liveLogs = new Map<
    string,
    Set<(offset: bigint, entries: Uint8Array[], synced: boolean) => void>
  >();
  readonly noiseKey: Uint8Array<ArrayBuffer>;
  readonly nodeId: Uint8Array<ArrayBuffer>;
  readonly name: string;
  version = 1n;
  #running: Session[] = [];
  #said = 0;

  constructor(
    readonly index: number,
    readonly size: { sessions: number; projects: number; running: number },
  ) {
    this.noiseKey = key(index, 1);
    this.nodeId = key(index, 2);
    this.name = names[index]!;
    const paths = Array.from(
      { length: size.projects },
      (_, p) => `/work/sam/code/m${index}/app-${String(p).padStart(3, "0")}`,
    );
    paths.forEach((path, p) => {
      this.put(
        PROJECTS,
        path,
        toBinary(ProjectSchema, create(ProjectSchema, { path, addedMs: BigInt(now - p * 9e7) })),
      );
    });
    for (let s = 0; s < size.sessions; s++) {
      const id = sessionId(index, s);
      const agent = agents[s % 3]!;
      const native = `0${index}${String(s).padStart(6, "0")}-synthetic-native-session`;
      const cwd = paths[(s * s + s) % paths.length]!;
      const title = `Synthetic conversation ${s}: ${long.slice(0, 20 + (s % 50))}`;
      const at = BigInt(now - s * 1_800_000);
      const session = create(SessionSchema, {
        id,
        title,
        agent,
        native,
        cwd,
        state: s < size.running ? SessionState.RUNNING : SessionState.IDLE,
        createdMs: at,
        activeMs: at,
        model: "synthetic-model",
        effort: "high",
        permission: "full",
        turns: BigInt((s % 20) + 1),
        branch: s % 3 ? `feature/topic-${s % 90}` : "main",
        unlisted: s >= size.running && s % 3 === 2,
        scratch: s % 40 === 39,
        lastTurn: s < size.running ? undefined : { status: TurnStatus.COMPLETED },
        background: Array.from({ length: s % 8 ? 0 : 3 }, (_, b) => ({
          task: `${id}-${b}`,
          title: long,
        })),
      });
      if (s < size.running) this.#running.push(session);
      this.put(SESSIONS, id, toBinary(SessionSchema, session));
      this.put(
        HISTORY,
        `${agent}/${native}`,
        toBinary(
          PastSessionSchema,
          create(PastSessionSchema, {
            id: `${agent}/${native}`,
            agent,
            native,
            cwd,
            title,
            updatedMs: at,
            session: s % 10 ? id : "",
          }),
        ),
      );
      this.#usage(session, 1);
      if (s < size.running || s % 300 === 0)
        this.put(
          REQUESTS,
          `request-${s}`,
          toBinary(
            RequestSchema,
            create(RequestSchema, {
              id: `request-${s}`,
              sessionId: id,
              answer: { optionId: "allow" },
              kind: { case: "permission", value: { tool: "Synthetic" } },
            }),
          ),
        );
    }
    for (let h = 0; h < size.sessions; h++)
      this.put(
        USAGE_HOURS,
        `hour-${h}`,
        toBinary(
          HourUsageSchema,
          create(HourUsageSchema, {
            hourMs: BigInt(now - h * 1_200_000),
            agent: agents[h % 3]!,
            cwd: paths[h % paths.length]!,
            usage: { model: "synthetic-model", requests: 9n, cost: 0.1, tokens: { input: 900n } },
          }),
        ),
      );
    for (const id of agents)
      this.put(
        AGENTS,
        id,
        toBinary(
          AgentSchema,
          create(AgentSchema, {
            id,
            name: id,
            models: [{ id: "synthetic-model", name: "Synthetic" }],
            permissions: [{ id: "full", label: "Full" }],
          }),
        ),
      );
  }

  get key() {
    return hex(this.noiseKey);
  }

  #usage(session: Session, cost: number) {
    const id = usageId(session.agent, session.native);
    this.put(
      USAGE,
      id,
      toBinary(
        SessionUsageSchema,
        create(SessionUsageSchema, {
          agent: session.agent,
          native: session.native,
          cwd: session.cwd,
          updatedMs: session.activeMs,
          context: 90_000n,
          window: 200_000n,
          models: ["synthetic-model", "synthetic-small"].map((model) => ({
            model,
            requests: 12n,
            cost,
            tokens: { input: 1200n, output: 3400n, cacheRead: 560_000n },
          })),
        }),
      ),
    );
  }

  put(collection: string, id: string, data: Uint8Array) {
    let held = this.collections.get(collection);
    if (!held) {
      held = new Map();
      this.collections.set(collection, held);
    }
    const row: Row = { id, version: this.version++, data, deleted: false };
    held.set(id, row);
    for (const mirror of this.mirrors) if (mirror.collection === collection) mirror.changed(row);
  }

  remove(collection: string, id: string) {
    this.collections.get(collection)?.delete(id);
    for (const mirror of this.mirrors) if (mirror.collection === collection) mirror.deleted(id);
  }

  /** An agent goes on: its conversation's activity and cost, as a Node says so. */
  work(tick: number) {
    const session = this.#running[tick % this.#running.length];
    if (!session) return;
    session.activeMs = BigInt(Date.now());
    this.put(SESSIONS, session.id, toBinary(SessionSchema, session));
    this.#usage(session, 1 + tick / 100);
  }

  /** The reply being written in session grows. */
  say(session: string) {
    this.#said++;
    const listeners = this.liveLogs.get(liveLog(session));
    if (!listeners?.size) return;
    const entry = toBinary(
      LiveEntrySchema,
      create(LiveEntrySchema, {
        change: {
          case: "whole",
          value: create(ItemSchema, {
            id: `${session}-reply`,
            kind: {
              case: "agent",
              value: { text: "A synthetic sentence. ".repeat(this.#said % 90) },
            },
          }),
        },
      }),
    );
    const offset = BigInt(this.#said);
    for (const emit of listeners) emit(offset, [entry], true);
  }
}

const copied = (row: Row): Row => ({ ...row, data: new Uint8Array(row.data) });

class SyntheticMirror {
  synced = false;
  live = false;
  #rows: Held = new Map();
  #closed = false;
  #waiting: Row[] = [];
  constructor(
    readonly node: Node,
    readonly collection: string,
    private batchRows: () => number,
    readonly onChange?: (changes: RowChanges) => void,
    copy?: MirrorCopy,
  ) {
    for (const row of copy?.rows ?? []) this.#rows.set(row.id, copied(row));
    this.synced = !!copy;
  }
  start() {
    if (this.#closed) return;
    this.#waiting = [...(this.node.collections.get(this.collection)?.values() ?? [])].filter(
      (row) => this.#rows.get(row.id)?.version !== row.version,
    );
    this.node.mirrors.add(this);
    this.#page();
  }
  #page() {
    if (this.#closed) return;
    let bytes = 0;
    let count = 0;
    const limit = this.batchRows();
    while (count < this.#waiting.length && count < limit && bytes < pageBytes)
      bytes += this.#waiting[count++]!.data.length;
    const upserted = this.#waiting.splice(0, count);
    for (const row of upserted) this.#rows.set(row.id, row);
    if (!this.#waiting.length) this.synced = this.live = true;
    this.onChange?.({ upserted: upserted.map(copied), removed: [] });
    if (this.#waiting.length) setTimeout(() => this.#page(), 1);
  }
  changed(row: Row) {
    if (this.#closed || !this.live) return;
    this.#rows.set(row.id, row);
    this.onChange?.({ upserted: [copied(row)], removed: [] });
  }
  deleted(id: string) {
    if (this.#closed || !this.live) return;
    this.#rows.delete(id);
    this.onChange?.({ upserted: [], removed: [id] });
  }
  get size() {
    return this.#rows.size;
  }
  get(id: string) {
    const row = this.#rows.get(id);
    return row && copied(row);
  }
  rows() {
    return [...this.#rows.values()].map(copied)[Symbol.iterator]();
  }
  copy(): MirrorCopy | undefined {
    if (!this.synced) return undefined;
    return {
      node: this.node.noiseKey,
      collection: this.collection,
      epoch: new Uint8Array(16),
      seq: this.node.version,
      rows: [...this.rows()],
    };
  }
  close() {
    this.#closed = true;
    this.node.mirrors.delete(this);
  }
}

class SyntheticRemote {
  state: "connected" | "waiting" | "closed" = "waiting";
  #watchers = new Set<(state: string) => void>();
  #mirrors = new Set<SyntheticMirror>();
  #logs = new Set<() => void>();
  constructor(
    readonly node: Node,
    ready: Promise<void>,
    private batchRows: () => number,
  ) {
    void ready.then(() => {
      if (this.state === "closed") return;
      this.state = "connected";
      for (const watcher of [...this.#watchers]) watcher(this.state);
      for (const mirror of this.#mirrors) mirror.start();
    });
  }
  get key() {
    return this.node.noiseKey;
  }
  watch(fn: (state: string) => void) {
    this.#watchers.add(fn);
    fn(this.state);
    return () => this.#watchers.delete(fn);
  }
  watchPending() {
    return () => {};
  }
  mirror(collection: string, onChange?: (changes: RowChanges) => void, copy?: MirrorCopy) {
    if (this.state === "closed") throw new Error("The synthetic Remote is closed");
    const mirror = new SyntheticMirror(this.node, collection, this.batchRows, onChange, copy);
    this.#mirrors.add(mirror);
    if (this.state === "connected") setTimeout(() => mirror.start(), 1);
    return mirror;
  }
  log(
    name: string,
    handler: { entries: (offset: bigint, entries: Uint8Array[], synced: boolean) => void },
  ) {
    let closed = false;
    if (name.startsWith(liveLog(""))) {
      const emit = (offset: bigint, entries: Uint8Array[], synced: boolean) => {
        if (!closed) handler.entries(offset, entries, synced);
      };
      let listeners = this.node.liveLogs.get(name);
      if (!listeners) {
        listeners = new Set();
        this.node.liveLogs.set(name, listeners);
      }
      listeners.add(emit);
      setTimeout(() => emit(0n, [], true), 5);
      const stop = () => {
        closed = true;
        listeners.delete(emit);
        if (!listeners.size) this.node.liveLogs.delete(name);
        this.#logs.delete(stop);
      };
      this.#logs.add(stop);
      return { close: stop };
    }
    const entries = Array.from({ length: 100 }, (_, i) =>
      toBinary(
        ItemSchema,
        create(ItemSchema, {
          id: `${name}-${i}`,
          kind: {
            case: i % 4 ? "agent" : "user",
            value: { text: `Synthetic message ${i}. ${long}. `.repeat(1 + (i % 6)) },
          },
        }),
      ),
    );
    setTimeout(() => {
      if (!closed && name.startsWith(transcriptLog(""))) handler.entries(0n, entries, true);
    }, 5);
    return {
      close: () => {
        closed = true;
      },
    };
  }
  async query(): Promise<Uint8Array> {
    throw new Error("The synthetic Node answers no question");
  }
  async command() {
    throw new Error("The synthetic Node takes no command");
  }
  async openChannel() {
    throw new Error("The synthetic Node opens no channel");
  }
  async resume() {
    throw new Error("The synthetic Node takes no command");
  }
  withdraw() {}
  close() {
    for (const mirror of this.#mirrors) mirror.close();
    for (const stop of [...this.#logs]) stop();
    if (this.state === "closed") return;
    this.state = "closed";
    for (const watcher of [...this.#watchers]) watcher(this.state);
  }
}

export class SyntheticNetwork {
  readonly nodes: Node[];
  /** How often the Network was connected to anew. */
  connected = 0;
  /** Maximum rows sent per mirror batch; lowered to test many small batches. */
  batchRows = pageRows;
  #timers: ReturnType<typeof setInterval>[] = [];

  constructor(sizes: { sessions: number; projects: number; running: number }[]) {
    this.nodes = sizes.map((size, index) => new Node(index, size));
  }

  node(noiseKey: string): Node {
    return this.nodes.find((node) => node.key === noiseKey)!;
  }

  /** Its agents work until what this returns is called. */
  work(reading: () => string): () => void {
    let tick = 0;
    this.#timers.push(
      setInterval(() => {
        tick++;
        this.nodes[0]!.work(tick);
        if (tick % 5 === 0) for (const node of this.nodes.slice(1)) node.work(tick);
        const session = reading();
        const node = this.nodes[Number(session[0])];
        if (session) node?.say(session);
      }, 200),
    );
    return () => {
      for (const timer of this.#timers.splice(0)) clearInterval(timer);
    };
  }

  /** Puts it in the place of what keywire opens. */
  install(state: typeof State, kept: typeof KeptDevice): void {
    const network = key(9, 3);
    const device = {
      node: this.nodes[0]!.noiseKey,
      network,
      url: undefined,
      keypair: { publicKey: key(8, 4) },
      roster: {
        owners: () =>
          this.nodes.map((node) => ({
            noiseKey: node.noiseKey,
            nodeId: node.nodeId,
            name: node.name,
            meta: new TextEncoder().encode("linux"),
            relays: [],
            conflict: false,
          })),
        admitted: (noiseKey: Uint8Array) => ({ name: this.node(hex(noiseKey))?.name }),
        networkName: () => "Synthetic",
      },
      watchRoster: () => () => {},
      client: () => ({
        watch: (fn: (peers: unknown[]) => void) => {
          fn(this.nodes.map((node) => ({ key: node.noiseKey, rtt: 12 })));
          return () => {};
        },
        connect: async () => {},
        close: () => {},
      }),
    };
    Object.assign(kept, { open: async () => device });
    Object.assign(state, {
      open: async () => {
        this.connected++;
        const ready = new Promise<void>((resolve) => setTimeout(resolve, handshake));
        const remotes = new Map<string, SyntheticRemote>();
        return {
          extension: () => ({}),
          node: (noiseKey: Uint8Array) => {
            const id = hex(noiseKey);
            let remote = remotes.get(id);
            if (!remote || remote.state === "closed") {
              remote = new SyntheticRemote(this.node(id), ready, () => this.batchRows);
              remotes.set(id, remote);
            }
            return remote as unknown as Remote;
          },
          close: async () => {
            for (const remote of remotes.values()) remote.close();
          },
        };
      },
    });
  }
}
