import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type CommandOutcome, type Remote, State } from "@openvandra/keywire/state";
import { AGENTS, AgentSchema, API, SESSIONS, SessionSchema, SessionState } from "@vandra/app";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { nameOf } from "./interface.ts";
import { hex } from "./outbox.ts";
import { toldOn } from "./told-mirror.ts";

type FakeMirrorRecord = {
  collection: string;
  closed: boolean;
  onChange?: (changes: {
    upserted: { id: string; version: bigint; data: Uint8Array; deleted: boolean }[];
    removed: string[];
  }) => void;
  rows: Map<string, { id: string; version: bigint; data: Uint8Array; deleted: boolean }>;
  synced: boolean;
  live: boolean;
};

function makeFakeNode(fill: number, name: string) {
  const key = new Uint8Array(32).fill(fill);
  const nodeId = new Uint8Array(32).fill(fill + 40);
  const commands: { name: string; payload: Uint8Array }[] = [];
  const mirrorsOpened: FakeMirrorRecord[] = [];
  const watchers = new Set<(state: string) => void>();
  let closed = false;
  let commandHandler: ((name: string, payload: Uint8Array) => Promise<CommandOutcome>) | undefined;
  const collections = new Map<
    string,
    Map<string, { id: string; version: bigint; data: Uint8Array; deleted: boolean }>
  >();
  let seq = 1n;
  const put = (collection: string, id: string, data: Uint8Array) => {
    let col = collections.get(collection);
    if (!col) {
      col = new Map();
      collections.set(collection, col);
    }
    const row = { id, version: seq++, data, deleted: false };
    col.set(id, row);
    for (const m of mirrorsOpened) {
      if (!m.closed && m.collection === collection) {
        m.rows.set(id, row);
        m.synced = true;
        m.live = true;
        m.onChange?.({ upserted: [row], removed: [] });
      }
    }
  };
  const remote = {
    get state() {
      return closed ? "closed" : "connected";
    },
    watch(fn: (state: string) => void) {
      watchers.add(fn);
      fn(closed ? "closed" : "connected");
      return () => {
        watchers.delete(fn);
      };
    },
    watchPending() {
      return () => {};
    },
    mirror(collection: string, onChange?: FakeMirrorRecord["onChange"]) {
      const initial = new Map(collections.get(collection) ?? []);
      const rec: FakeMirrorRecord = {
        collection,
        closed: false,
        onChange,
        rows: initial,
        synced: false,
        live: false,
      };
      mirrorsOpened.push(rec);
      const mirror = {
        get synced() {
          return rec.synced;
        },
        get live() {
          return rec.live;
        },
        get size() {
          return rec.rows.size;
        },
        get(id: string) {
          return rec.rows.get(id);
        },
        rows() {
          return rec.rows.values();
        },
        copy() {
          return undefined;
        },
        close() {
          rec.closed = true;
        },
      };
      queueMicrotask(() => {
        if (rec.closed) return;
        rec.synced = true;
        rec.live = true;
        onChange?.({ upserted: [...rec.rows.values()], removed: [] });
      });
      return mirror;
    },
    log() {
      return { close() {} };
    },
    query: async () => new Uint8Array(),
    command: async (
      cmdName: string,
      payload: Uint8Array = new Uint8Array(),
    ): Promise<CommandOutcome> => {
      commands.push({ name: cmdName, payload });
      if (commandHandler) return commandHandler(cmdName, payload);
      return { accepted: true, result: new Uint8Array() };
    },
    openChannel: async () => ({
      async send() {},
      recv: () => new Promise<Uint8Array | null>(() => {}),
      abandon() {},
    }),
    outcome: async () => ({ state: "unknown" as const, message: "" }),
    withdraw() {},
    close() {
      if (closed) return;
      closed = true;
      for (const m of mirrorsOpened) m.closed = true;
      for (const w of [...watchers]) w("closed");
    },
  } as unknown as Remote;
  return {
    key,
    keyHex: hex(key),
    nodeId,
    name,
    commands,
    setHandler(fn: (name: string, payload: Uint8Array) => Promise<CommandOutcome>) {
      commandHandler = fn;
    },
    put,
    remote,
  };
}

function installNode(node: ReturnType<typeof makeFakeNode>) {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const ownPublicKey = new Uint8Array(32).fill(77);
  const device = {
    node: node.key,
    network: new Uint8Array(32).fill(91),
    url: undefined,
    keypair: { publicKey: ownPublicKey },
    roster: {
      owners: () => [
        {
          noiseKey: node.key,
          nodeId: node.nodeId,
          name: node.name,
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        },
      ],
      admitted: (k: Uint8Array) => (hex(k) === node.keyHex ? { name: node.name } : undefined),
      networkName: () => "CompactNet",
    },
    watchRoster: () => () => {},
    client: () => ({
      watch: (fn: (peers: unknown[]) => void) => {
        fn([{ key: node.key, rtt: 10 }]);
        return () => {};
      },
      connect: async () => {},
      close: () => {},
    }),
  };
  Object.assign(KeptDevice, { open: async () => device });
  Object.assign(State, {
    open: async () => ({
      extension: () => ({}),
      node: (k: Uint8Array) => {
        if (hex(k) !== node.keyHex) throw new Error("Unknown node");
        return node.remote;
      },
      close: async () => {},
    }),
  });
  return () => {
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  };
}

test("NativeClient.compact sends session.compact, tracks pending, surfaces rejection, and blocks duplicate calls", async () => {
  const node = makeFakeNode(12, "Compact Node");
  node.put(
    AGENTS,
    "fake",
    toBinary(AgentSchema, create(AgentSchema, { id: "fake", name: "Fake", compact: true })),
  );
  node.put(
    SESSIONS,
    "s1",
    toBinary(
      SessionSchema,
      create(SessionSchema, {
        id: "s1",
        native: "s1",
        agent: "fake",
        state: SessionState.RUNNING,
      }),
    ),
  );
  const restore = installNode(node);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();
    client.open("s1");

    let finish!: (outcome: CommandOutcome) => void;
    node.setHandler(
      () =>
        new Promise<CommandOutcome>((resolve) => {
          finish = resolve;
        }),
    );

    const first = client.compact("s1", client.snapshot.nodeId);
    expect(client.snapshot.sessionCommands.get("s1")?.phase).toBe("pending");
    expect(client.snapshot.sessionCommands.get("s1")?.operation).toBe("compact");

    // A second concurrent call is refused without sending a second wire command.
    let duplicateError = "";
    try {
      await client.compact("s1", client.snapshot.nodeId);
    } catch (cause) {
      duplicateError = cause instanceof Error ? cause.message : String(cause);
    }
    expect(duplicateError).toContain("not been reconciled");
    expect(node.commands.length).toBe(1);
    expect(node.commands[0]!.name).toBe(nameOf(API.sessionCompact));
    expect(fromBinary(API.sessionCompact.input, node.commands[0]!.payload).sessionId).toBe("s1");

    finish({ accepted: true, result: new Uint8Array() });
    await first;
    expect(client.snapshot.sessionCommands.get("s1")?.phase).toBe("accepted");

    // Node rejection surfaces the Node's message.
    node.setHandler(async () => ({
      accepted: false,
      code: "rejected",
      message: "Nothing to compact yet",
    }));
    let rejected = "";
    try {
      await client.compact("s1", client.snapshot.nodeId);
    } catch (cause) {
      rejected = cause instanceof Error ? cause.message : String(cause);
    }
    expect(rejected).toBe("Nothing to compact yet");
    expect(client.snapshot.sessionCommands.get("s1")?.phase).toBe("rejected");

    // Switching Nodes rejects stale originNode.
    let wrongNode = "";
    try {
      await client.compact("s1", "other-node");
    } catch (cause) {
      wrongNode = cause instanceof Error ? cause.message : String(cause);
    }
    expect(wrongNode).toContain("selected Node changed");
  } finally {
    await client.close();
    restore();
  }
});
