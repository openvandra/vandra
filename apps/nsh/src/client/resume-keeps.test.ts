import { LogSubscription, type Remote } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { nodeConnection } from "./node-connection.ts";
import { hex } from "./outbox.ts";
import {
  collected,
  install,
  machine,
  paired,
  parts,
  remaining,
  resumed,
  tail,
  titles,
} from "./resume-machines.ts";
import { toldOn } from "./told-mirror.ts";

test("coming back keeps what was read until the Node says otherwise", async () => {
  const a = machine(1, { s1: "One", s2: "Two", s3: "Three" });
  const b = machine(2, { other: "Elsewhere" });
  const { client, cluster } = await paired([a, b]);
  try {
    const old = { ...a.sessions };
    expect(titles(client.snapshot.sessions)).toEqual(old);
    const third = client.snapshot.sessions.find((entry) => entry.id === "s3");
    const networks: unknown[] = [];
    const seen = new Set<string>();
    client.watchNetwork((network) => networks.push(network));
    const unwatch = client.watch((next) => seen.add(JSON.stringify(titles(next.sessions))));

    a.sessions = { s1: "One, renamed", s3: "Three", s4: "Four" };
    const go = cluster.hold();
    const resuming = client.resume();
    await toldOn();
    expect(titles(client.snapshot.sessions)).toEqual(old);
    go();
    await resuming;
    const back = cluster.connections[1]!;
    back.link();
    await toldOn();
    expect(client.snapshot.connected).toBe(true);
    expect(client.snapshot.sessionsReady).toBe(false);
    expect(titles(client.snapshot.sessions)).toEqual(old);
    expect(titles(client.network!.node(hex(b.key))!.sessions.list)).toEqual(b.sessions);

    back.tell();
    await toldOn();
    await toldOn();
    unwatch();
    expect(client.snapshot.sessionsReady).toBe(true);
    expect(titles(client.snapshot.sessions)).toEqual(a.sessions);
    // A row that did not change is the one held, and the lists were never bare.
    expect(client.snapshot.sessions.find((entry) => entry.id === "s3")).toBe(third);
    const now = JSON.stringify(titles(client.snapshot.sessions));
    expect([...seen].filter((list) => list !== JSON.stringify(old) && list !== now)).toEqual([]);
    expect(networks.every(Boolean)).toBe(true);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("nothing is sent while the lists are held, and then on the new connection alone", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { s1: "The same id elsewhere" });
  const { client, cluster } = await paired([a, b]);
  try {
    const node = hex(a.key);
    client.open("s1");
    await toldOn();
    const writes = () => [
      client.sendTo("s1", "Synthetic", [], false, node),
      client.renameSession("s1", "Renamed", node),
      client.answer("request", "allow", node, "s1"),
    ];
    const refused = async () => {
      for (const outcome of await Promise.allSettled(writes()))
        expect(outcome.status).toBe("rejected");
      for (const connection of cluster.connections) expect(connection.sent).toEqual([]);
    };
    const go = cluster.hold();
    const resuming = client.resume();
    await toldOn();
    await refused();
    go();
    await resuming;
    // The new connection is made and has not reached the Node yet.
    await refused();

    const back = cluster.connections[1]!;
    back.link();
    await toldOn();
    void client.sendTo("s1", "Synthetic", [], false, node).catch(() => {});
    await toldOn();
    await toldOn();
    expect(cluster.connections[0]!.sent).toEqual([]);
    expect(back.sent.length).toBe(1);
    expect(back.sent[0]!.startsWith(`${node}:`)).toBe(true);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("the open conversation and its unsent messages stay, and what came since is added", async () => {
  const a = machine(1, { s1: "One" });
  a.said = ["first", "second"];
  const { client, cluster } = await paired([a]);
  try {
    client.open("s1");
    await toldOn();
    await toldOn();
    const said = () => client.snapshot.items.map((item) => item.id);
    expect(said()).toEqual(["first", "second"]);
    await client.sendTo("s1", "Synthetic", [], false, hex(a.key));
    await toldOn();
    const unsent = client.snapshot.unsent.length;
    expect(unsent).toBeGreaterThan(0);
    const seen = new Set<string>();
    const waiting = new Set<number>();
    const unwatch = client.watch((next) => {
      seen.add(next.items.map((item) => item.id).join(" "));
      waiting.add(next.unsent.length);
    });
    a.said = ["first", "second", "third"];
    const resuming = client.resume();
    await toldOn();
    await resuming;
    cluster.connections[1]!.link();
    await toldOn();
    cluster.connections[1]!.tell();
    await toldOn();
    await toldOn();
    unwatch();
    expect(said()).toEqual(["first", "second", "third"]);
    expect(client.snapshot.catchingUp).toBe(false);
    expect([...seen]).toEqual(["first second", "first second third"]);
    expect([...waiting]).toEqual([unsent]);

    // Re-selecting the already open conversation preserves what was read;
    // opening an uncached conversation starts empty until the Node replies.
    client.open("s1");
    expect(said()).toEqual(["first", "second", "third"]);
    client.open("s2");
    expect(said()).toEqual([]);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("a Node gone while away leaves no conversation open on another", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { s1: "The same id elsewhere" });
  const { client, cluster } = await paired([b, a]);
  try {
    await client.selectNode(hex(a.key));
    client.open("s1");
    await toldOn();
    cluster.connections[0]!.sent.length = 0;
    const machines = install([b]);
    await client.resume();
    machines.connections[0]!.link();
    machines.connections[0]!.tell();
    await toldOn();
    await toldOn();
    expect(client.snapshot.nodeId).toBe(hex(b.key));
    expect(client.snapshot.selected).toBe("");
    expect(titles(client.snapshot.sessions)).toEqual(b.sessions);
    await expect(client.sendTo("s1", "Synthetic", [], false, hex(a.key))).rejects.toThrow();
    expect(cluster.connections[0]!.sent).toEqual([]);
    expect(machines.connections[0]!.sent).toEqual([]);
    machines.restore();
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("a conversation begun anew or far behind is read from its end, never bare", async () => {
  const a = machine(1, { s1: "One" });
  a.said = ["first", "second"];
  const opened = await paired([a]);
  const { client, cluster } = opened;
  try {
    client.open("s1");
    await toldOn();
    await toldOn();
    const said = () => client.snapshot.items.map((item) => item.id);
    const seen = new Set<string>();
    client.watch((next) => seen.add(next.items.map((item) => item.id).join(" ")));

    a.epoch = new Uint8Array(16).fill(8);
    a.said = ["anew", "again"];
    await resumed(opened);
    expect(said()).toEqual(["anew", "again"]);
    expect(client.snapshot.moreHistory).toBe(false);

    const later = Array.from({ length: tail + 1 }, (_, index) => `later ${index}`);
    a.said = [...a.said, ...later];
    await resumed(opened);
    expect(said()).toEqual(later.slice(1));
    expect(client.snapshot.moreHistory).toBe(true);
    expect([...seen]).toEqual(["first second", "anew again", later.slice(1).join(" ")]);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("cut off with some rows read, the next connection still settles all of them", async () => {
  const a = machine(1, { s1: "One", s2: "Two", s3: "Three" });
  const opened = await paired([a]);
  const { client, cluster } = opened;
  try {
    a.sessions = { s1: "One, renamed", s3: "Three" };
    await client.resume();
    cluster.connections[1]!.link();
    cluster.connections[1]!.tellSome();
    await toldOn();
    await toldOn();
    const some = { s1: "One, renamed", s2: "Two", s3: "Three" };
    expect(titles(client.snapshot.sessions)).toEqual(some);
    expect(client.snapshot.sessionsReady).toBe(false);

    await client.resume();
    cluster.connections[2]!.link();
    await toldOn();
    expect(titles(client.snapshot.sessions)).toEqual(some);
    cluster.connections[2]!.tell();
    await toldOn();
    await toldOn();
    expect(titles(client.snapshot.sessions)).toEqual(a.sessions);
    expect(client.snapshot.sessionsReady).toBe(true);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("however often it comes back, no connection left behind stays in memory", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { other: "Elsewhere" });
  a.said = ["first"];
  const opened = await paired([a, b]);
  const { client, cluster } = opened;
  try {
    client.open("s1");
    await toldOn();
    const left: ReturnType<typeof parts> = [];
    for (let time = 1; time <= 20; time++) {
      left.push(...parts(client, [a, b], time));
      await resumed(opened);
    }
    const now = new WeakRef(client.network!);
    expect(await remaining(left)).toEqual([]);
    expect(now.deref()).toBe(client.network);
    expect(client.snapshot.items.map((item) => item.id)).toEqual(["first"]);
  } finally {
    await client.close();
    cluster.restore();
  }
}, 60_000);

test("out of reach after coming back, the connection before is let go of", async () => {
  const a = machine(1, { s1: "One" });
  a.said = ["first"];
  const { client, cluster } = await paired([a]);
  try {
    client.open("s1");
    await toldOn();
    const left = parts(client, [a]);
    await client.resume();
    await toldOn();
    expect(await remaining(left)).toEqual([]);
    expect(client.snapshot.items.map((item) => item.id)).toEqual(["first"]);
  } finally {
    await client.close();
    cluster.restore();
  }
}, 60_000);

for (const where of ["open", "roster"] as const)
  test(`a resume failing at ${where} says so, waits for nothing, and can be made again`, async () => {
    const a = machine(1, { s1: "One" });
    const b = machine(2, { other: "Elsewhere" });
    a.said = ["first"];
    const opened = await paired([a, b]);
    const { client, cluster } = opened;
    try {
      client.open("s1");
      await toldOn();
      const left = parts(client, [a, b]);
      let shown = true;
      client.watchNetwork((network) => {
        shown = Boolean(network);
      });
      cluster.fail(where);
      await client.resume();
      expect(shown).toBe(false);
      expect(client.network).toBe(undefined);
      expect(client.snapshot.error).toContain(`Synthetic ${where} failure`);
      expect(nodeConnection(client.snapshot)).toBe("disconnected");
      expect(client.snapshot.catchingUp).toBe(false);
      expect(titles(client.snapshot.sessions)).toEqual(a.sessions);
      expect(client.snapshot.items.map((item) => item.id)).toEqual(["first"]);
      expect(await remaining(left)).toEqual([]);

      cluster.fail(undefined);
      await resumed(opened);
      expect(shown).toBe(true);
      expect(client.snapshot.connected).toBe(true);
      expect(client.snapshot.error).toBe("");
      expect(client.snapshot.catchingUp).toBe(false);
      expect(titles(client.snapshot.sessions)).toEqual(a.sessions);
      expect(client.snapshot.items.map((item) => item.id)).toEqual(["first"]);
    } finally {
      await client.close();
      cluster.restore();
    }
  }, 60_000);

// The transcript is emptied by the one and filled by the other: anything let
// in between them would show a conversation with nothing in it.
test("a log's reset and the entries that follow it come in one go", async () => {
  const told: string[] = [];
  const log = new LogSubscription(
    {} as Remote,
    { limits: { maxValue: 1024 } } as never,
    "synthetic",
    {
      reset: () => {
        told.push("reset");
        queueMicrotask(() => told.push("anything else"));
      },
      entries: () => told.push("entries"),
    },
    {},
  );
  const batch = {
    body: {
      case: "log",
      value: {
        epoch: new Uint8Array(16),
        reset: true,
        offset: 5n,
        entries: [new Uint8Array(1)],
        synced: true,
      },
    },
  };
  (log as unknown as { apply(env: unknown): void }).apply(batch);
  await toldOn();
  expect(told).toEqual(["reset", "entries", "anything else"]);
});

test("what was held of a Node not selected again goes once its time is up", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { other: "Elsewhere" });
  const grace = 1_000;
  const opened = await paired([a, b], { activeGraceMs: grace });
  const { client, cluster } = opened;
  try {
    await client.selectNode(hex(b.key));
    await client.selectNode(hex(a.key));
    const held = new WeakRef(client.network!.node(hex(b.key))!.activeCollections!);
    await resumed(opened);
    await new Promise<void>((resolve) => setTimeout(resolve, 2 * grace));
    await collected();
    expect(held.deref()).toBe(undefined);
    expect(titles(client.network!.node(hex(b.key))!.sessions.list)).toEqual(b.sessions);
  } finally {
    await client.close();
    cluster.restore();
  }
});
