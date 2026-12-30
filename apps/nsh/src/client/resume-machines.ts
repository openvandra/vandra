import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type Remote, type RowChanges, State } from "@openvandra/keywire/state";
import { ItemSchema, SESSIONS, SessionSchema, transcriptLog } from "@vandra/app";
import { NativeClient } from "./client.ts";
import { hex } from "./outbox.ts";
import { toldOn } from "./told-mirror.ts";

type Titles = Record<string, string>;
export type Machine = {
  key: Uint8Array<ArrayBuffer>;
  sessions: Titles;
  said: string[];
  epoch: Uint8Array;
};
type LogHandler = {
  reset?(offset: bigint, epoch: Uint8Array): void;
  entries(offset: bigint, entries: Uint8Array[], synced: boolean): void;
};

export const machine = (fill: number, sessions: Titles): Machine => ({
  key: new Uint8Array(32).fill(fill),
  sessions,
  said: [],
  epoch: new Uint8Array(16).fill(7),
});
// The most a Node sends of a conversation at once.
export const tail = 100;

// Each opening of the State is a connection of its own, which counts what is
// sent on it, and connects and tells its rows only once let.
class Connection {
  readonly sent: string[] = [];
  #links: (() => void)[] = [];
  #rows: ((some?: boolean) => void)[] = [];
  #linked = false;
  #told = false;

  link() {
    this.#linked = true;
    for (const fn of this.#links.splice(0)) fn();
  }

  tell() {
    this.#told = true;
    for (const fn of this.#rows.splice(0)) fn();
  }

  /** The first row of each collection, and not yet that there are no more. */
  tellSome() {
    for (const fn of this.#rows) fn(true);
  }

  remote(node: Machine): Remote {
    const name = hex(node.key);
    let state = "waiting";
    const watchers = new Set<(state: string) => void>();
    const linked = () => {
      if (state === "closed") return;
      state = "connected";
      for (const fn of [...watchers]) fn(state);
    };
    if (this.#linked) state = "connected";
    else this.#links.push(linked);
    const send = async (kind: string) => {
      this.sent.push(`${name}:${kind}`);
      return { accepted: true, result: new Uint8Array() };
    };
    return {
      get state() {
        return state;
      },
      watch(fn: (state: string) => void) {
        watchers.add(fn);
        fn(state);
        return () => watchers.delete(fn);
      },
      watchPending: () => () => {},
      mirror: (collection: string, changed?: (changes: RowChanges) => void) => {
        const mirror = {
          synced: false,
          live: false,
          copy: () => undefined,
          rows: () => [],
          close: () => {},
        };
        let closed = false;
        mirror.close = () => {
          closed = true;
        };
        const tell = (some = false) => {
          if (closed) return;
          mirror.synced = mirror.live = !some;
          const all = collection === SESSIONS ? Object.entries(node.sessions) : [];
          const rows = some ? all.slice(0, 1) : all;
          changed?.({
            upserted: rows.map(([id, title]) => ({
              id,
              version: 1n,
              deleted: false,
              data: toBinary(
                SessionSchema,
                create(SessionSchema, { id, title, agent: "claude", cwd: "/work/app" }),
              ),
            })),
            removed: [],
          });
        };
        if (this.#told) queueMicrotask(() => tell());
        else this.#rows.push(tell);
        return mirror;
      },
      log: (
        log: string,
        handler: LogHandler,
        options: { from?: { epoch: Uint8Array; offset: bigint } } = {},
      ) => {
        let closed = false;
        const tell = (some = false) => {
          if (closed || some) return;
          const said = log.startsWith(transcriptLog("")) ? node.said : [];
          const from = options.from;
          const same = from && hex(from.epoch) === hex(node.epoch);
          const follows = same && said.length - Number(from.offset) <= tail;
          const at = follows ? from.offset : BigInt(Math.max(0, said.length - tail));
          if (!follows) handler.reset?.(at, node.epoch);
          handler.entries(
            at,
            said
              .slice(Number(at))
              .map((id) =>
                toBinary(
                  ItemSchema,
                  create(ItemSchema, { id, kind: { case: "agent", value: { text: id } } }),
                ),
              ),
            true,
          );
        };
        if (this.#told) queueMicrotask(() => tell());
        else this.#rows.push(tell);
        return {
          close() {
            closed = true;
          },
        };
      },
      query: async () => new Uint8Array(),
      command: (kind: string) => send(kind),
      resume: () => send("resume"),
      openChannel: async () => {
        throw new Error("The synthetic Node opens no channel");
      },
      withdraw() {},
      close() {
        state = "closed";
      },
    } as unknown as Remote;
  }
}

export function install(machines: Machine[]) {
  const before = { state: State.open, kept: KeptDevice.open };
  const connections: Connection[] = [];
  let failing: "open" | "roster" | undefined;
  let rosterChanged = () => {};
  let standingChanged = (_: { standing: string }) => {};
  const device = {
    node: machines[0]!.key,
    network: new Uint8Array(32).fill(95),
    url: undefined,
    keypair: { publicKey: new Uint8Array(32).fill(66) },
    roster: {
      owners: () => {
        if (failing === "roster") throw new Error("Synthetic roster failure");
        return machines.map((node) => ({
          noiseKey: node.key,
          nodeId: node.key,
          name: "Synthetic",
          meta: new Uint8Array(),
          relays: [],
          conflict: false,
        }));
      },
      admitted: () => ({ name: "Synthetic" }),
      networkName: () => "Synthetic",
    },
    watchRoster: (fn: () => void) => {
      rosterChanged = fn;
      return () => {
        rosterChanged = () => {};
      };
    },
    watch: (fn: typeof standingChanged) => {
      standingChanged = fn;
      return () => {
        standingChanged = () => {};
      };
    },
    client: () => ({ watch: () => () => {}, connect: async () => {}, close: () => {} }),
  };
  let opening: Promise<void> | undefined;
  Object.assign(KeptDevice, {
    open: async () => {
      await opening;
      return device;
    },
  });
  Object.assign(State, {
    open: async () => {
      if (failing === "open") throw new Error("Synthetic open failure");
      const connection = new Connection();
      connections.push(connection);
      return {
        extension: () => ({}),
        node: (key: Uint8Array) =>
          connection.remote(machines.find((node) => hex(node.key) === hex(key))!),
        close: async () => {},
      };
    },
  });
  return {
    connections,
    device,
    /** Has the next connections fail there, until told undefined. */
    fail(where: "open" | "roster" | undefined) {
      failing = where;
    },
    /** Tells that machines changed. */
    roster: () => rosterChanged(),
    /** Tells that this device lost its access. */
    revoke: () => standingChanged({ standing: "revoked" }),
    /** Holds what opens the pairing until the function returned is called. */
    hold() {
      let go = () => {};
      opening = new Promise((resolve) => {
        go = resolve;
      });
      return go;
    },
    restore() {
      Object.assign(State, { open: before.state });
      Object.assign(KeptDevice, { open: before.kept });
    },
  };
}

export async function paired(machines: Machine[], options?: { activeGraceMs: number }) {
  const cluster = install(machines);
  const client = new NativeClient(memoryDeviceStore(), undefined, options);
  const restoring = client.restore();
  while (!cluster.connections.length) await toldOn();
  cluster.connections[0]!.link();
  cluster.connections[0]!.tell();
  await restoring;
  await toldOn();
  await toldOn();
  return { client, cluster };
}

/** Comes back on a connection which reaches the Nodes and has all they say. */
export async function resumed({ client, cluster }: Awaited<ReturnType<typeof paired>>) {
  await client.resume();
  const back = cluster.connections.at(-1)!;
  back.link();
  back.tell();
  await toldOn();
  await toldOn();
}

/**
 * Has the engine collect what nothing reaches. It does so by itself once the
 * heap has grown, which a cycle made for it to collect tells of.
 */
export async function collected() {
  const cycle = () => {
    const loop: { self?: unknown } = {};
    loop.self = loop;
    return new WeakRef(loop);
  };
  const made = cycle();
  const grown: Uint8Array[] = [];
  while (made.deref()) {
    if (grown.length === 512) throw new Error("The engine collected nothing.");
    grown.push(new Uint8Array(1 << 20));
    await new Promise<void>((resolve) => setTimeout(resolve, 0));
  }
}

export const titles = (list: readonly { id: string; title: string }[]) =>
  Object.fromEntries(list.map((entry) => [entry.id, entry.title]));

/** What a connection consists of, held weakly, to see it go. */
export function parts(client: NativeClient, machines: Machine[], time = 1) {
  const network = client.network!;
  return [
    { what: `network ${time}`, ref: new WeakRef<object>(network) },
    ...machines.flatMap(({ key }, index) => {
      const node = network.node(hex(key))!;
      return [
        { what: `node ${index} of ${time}`, ref: new WeakRef<object>(node) },
        { what: `remote ${index} of ${time}`, ref: new WeakRef<object>(node.remote) },
      ];
    }),
  ];
}

/** Which of parts are still in memory, once the engine collected. */
export async function remaining(left: ReturnType<typeof parts>) {
  await collected();
  return left.filter(({ ref }) => ref.deref()).map(({ what }) => what);
}
