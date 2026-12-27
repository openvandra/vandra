import { Storage } from "nsh";
import { expect, test } from "nsh/test";
import { storedDrafts } from "../draft-box.ts";
import { localSendsFor } from "../local-sends.ts";
import { NativeClient } from "./client.ts";
import { clearOutboxStorage, outboxStorageKey } from "./node-store.ts";
import { hex } from "./outbox.ts";
import { beingStored } from "./outbox-storing.ts";
import { install, machine, paired, resumed } from "./resume-machines.ts";
import { toldOn } from "./told-mirror.ts";

/** Storage of its own, which can take long to write. */
function slowStorage() {
  const { getItem, setItem, removeItem } = Storage;
  const kept = new Map<string, string>();
  let written: Promise<void> | undefined;
  let go = () => {};
  const writing = new Set<string>();
  let early = 0;
  let passing = 0;
  let failDrafts = false;
  let blocked: string | undefined;
  let unreadable: string | undefined;
  Object.assign(Storage, {
    getItem: async (key: string) => {
      if (key === unreadable) throw new Error("Outbox read failed.");
      if (writing.has(key)) early++;
      return kept.get(key) ?? null;
    },
    setItem: async (key: string, value: string) => {
      if (key === blocked) throw new Error("Outbox write failed.");
      if (failDrafts && key.startsWith("native-drafts:")) throw new Error("Draft write failed.");
      writing.add(key);
      if (passing > 0) passing--;
      else await written;
      kept.set(key, value);
      writing.delete(key);
    },
    removeItem: async (key: string) => {
      if (key === blocked) throw new Error("Outbox removal failed.");
      kept.delete(key);
    },
  });
  return {
    kept,
    blockRead(key?: string) {
      unreadable = key;
    },
    blockOutbox(key?: string) {
      blocked = key;
    },
    failDrafts(value: boolean) {
      failDrafts = value;
    },
    /** How often it was read before what was being written was there. */
    early: () => early,
    /** Holds what is written, but for the next so many. */
    hold(but = 0) {
      passing = but;
      written = new Promise((resolve) => {
        go = () => {
          written = undefined;
          resolve();
        };
      });
    },
    go: () => go(),
    restore() {
      go();
      Object.assign(Storage, { getItem, setItem, removeItem });
    },
  };
}

const unsent = (client: NativeClient) => client.snapshot.unsent.map((message) => message.text);
const outcome = (sending: Promise<void>) =>
  sending.then(
    () => "sent",
    () => "refused",
  );

test("a message still being stored when the connection goes is sent once, on the next", async () => {
  const a = machine(1, { s1: "One" });
  const storage = slowStorage();
  const { client, cluster } = await paired([a]);
  try {
    const node = hex(a.key);
    storage.hold();
    const first = outcome(client.sendTo("s1", "M0", [], false, node));
    await toldOn();
    const resuming = client.resume();
    await toldOn();
    storage.go();
    await resuming;
    cluster.connections[1]!.link();
    cluster.connections[1]!.tell();
    await toldOn();
    await toldOn();
    expect(await first).toBe("sent");
    expect(unsent(client)).toEqual(["M0"]);
    expect(cluster.connections.map(({ sent }) => sent)).toEqual([[], [`${node}:resume`]]);
    expect(storage.early()).toBe(0);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

test("a message refused because the connection went is never listed as being sent", async () => {
  const a = machine(1, { s1: "One" });
  const storage = slowStorage();
  const { client, cluster } = await paired([a]);
  try {
    const node = hex(a.key);
    // M0 is stored and accepted; that it was is what takes long to store.
    storage.hold(1);
    await client.sendTo("s1", "M0", [], false, node);
    await toldOn();
    const seen = new Set<string>();
    client.watch((next) => seen.add(next.unsent.map((message) => message.text).join(" ")));
    const second = outcome(client.sendTo("s1", "M1", [], false, node));
    await toldOn();
    const resuming = client.resume();
    await toldOn();
    storage.go();
    await resuming;
    cluster.connections[1]!.link();
    cluster.connections[1]!.tell();
    await toldOn();
    await toldOn();
    expect(await second).toBe("refused");
    expect([...seen]).toEqual(["M0"]);
    expect(cluster.connections.map(({ sent }) => sent)).toEqual([[`${node}:resume`], []]);
    expect(storage.early()).toBe(0);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

test("stored too late, messages are not read before, which is told, and sent once after", async () => {
  const a = machine(1, { s1: "One" });
  const storage = slowStorage();
  const { client, cluster } = await paired([a]);
  try {
    const node = hex(a.key);
    client.open("s1");
    await toldOn();
    storage.hold();
    const first = outcome(client.sendTo("s1", "M0", [], false, node));
    await toldOn();
    // The second time the connection before has read nothing itself.
    for (const time of [1, 2]) {
      await client.resume();
      cluster.connections[time]!.link();
      cluster.connections[time]!.tell();
      await toldOn();
      expect(client.snapshot.connected).toBe(true);
      expect(client.snapshot.error).toContain("still being stored");
      expect(unsent(client)).toEqual(["M0"]);
    }
    expect(await outcome(client.sendTo("s1", "M1", [], false, node))).toBe("refused");
    expect(storage.early()).toBe(0);
    expect(cluster.connections.flatMap(({ sent }) => sent)).toEqual([]);

    storage.go();
    expect(await first).toBe("sent");
    await toldOn();
    await toldOn();
    expect(client.snapshot.error).toBe("");
    expect(unsent(client)).toEqual(["M0"]);
    expect(cluster.connections.map(({ sent }) => sent)).toEqual([[], [], [`${node}:resume`]]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
}, 60_000);

test("a Node removed and immediately readmitted cannot replay an old write", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { other: "Elsewhere" });
  const machines = [a, b];
  const storage = slowStorage();
  const { client, cluster } = await paired(machines);
  try {
    const node = hex(a.key);
    const draft = `${client.snapshot.networkId}/new`;
    client.drafts.keep(draft, [{ text: "keep this" }], new Map());
    storage.hold();
    const first = outcome(client.sendTo("s1", "M0", [], false, node));
    await toldOn();
    machines.shift();
    cluster.roster();
    machines.unshift(a);
    cluster.roster();
    await client.selectNode(node);
    await toldOn();
    storage.go();
    await toldOn();
    await toldOn();
    expect(await first).toBe("sent");
    expect(storage.early()).toBe(0);
    expect(cluster.connections[0]!.sent).toEqual([]);
    expect(unsent(client)).toEqual([]);
    expect(storage.kept.has(outboxStorageKey(client.snapshot.ownKey, node))).toBe(false);
    expect(
      client.drafts
        .take(draft)
        ?.value.map((part) => part.text)
        .join(""),
    ).toBe("M0\n\nkeep this");
    await client.sendTo("s1", "M1", [], false, node);
    await toldOn();
    expect(unsent(client)).toEqual(["M1"]);
    expect(cluster.connections[0]!.sent).toEqual([`${node}:resume`]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

async function openStored(cluster: ReturnType<typeof install>) {
  const client = new NativeClient(undefined, storedDrafts("removed"));
  const count = cluster.connections.length;
  const restoring = client.restore();
  while (cluster.connections.length === count) await toldOn();
  cluster.connections[count]!.link();
  cluster.connections[count]!.tell();
  await restoring;
  await toldOn();
  await toldOn();
  return client;
}

test("a failed draft write keeps removed text through restart without replay or duplication", async () => {
  const a = machine(1, { s1: "One" });
  const machines = [a, machine(2, { other: "Elsewhere" })];
  const storage = slowStorage();
  const cluster = install(machines);
  const open = () => openStored(cluster);
  let client = await open();
  try {
    const node = hex(a.key);
    const key = outboxStorageKey(client.snapshot.ownKey, node);
    const draft = `${client.snapshot.networkId}/new`;
    const text = () =>
      client.drafts
        .take(draft)
        ?.value.map((part) => part.text)
        .join("");
    client.drafts.keep(draft, [{ text: "existing" }], new Map());
    await client.drafts.flush();
    storage.failDrafts(true);
    storage.hold();
    const first = outcome(client.sendTo("s1", "unsent", [], false, node));
    await toldOn();
    machines.shift();
    cluster.roster();
    storage.go();
    await toldOn();
    await toldOn();
    expect(await first).toBe("sent");
    expect(text()).toBe("unsent\n\nexisting");
    expect(storage.kept.get(key)?.includes("unsent")).toBe(true);
    await client.close();

    machines.unshift(a);
    client = await open();
    expect(text()).toBe("unsent\n\nexisting");
    expect(storage.kept.get(key)?.includes("unsent")).toBe(true);
    expect(unsent(client)).toEqual([]);
    storage.failDrafts(false);
    await client.drafts.flush();
    await client.close();
    client = await open();
    expect(text()).toBe("unsent\n\nexisting");
    expect(storage.kept.has(key)).toBe(false);
    expect(cluster.connections.map(({ sent }) => sent)).toEqual([[], [], []]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

test("an interrupted removal restores only unsent text once before clearing the outbox", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { other: "Elsewhere" });
  const machines = [a, b];
  const storage = slowStorage();
  const cluster = install(machines);
  let client = await openStored(cluster);
  try {
    const { ownKey, networkId } = client.snapshot;
    const node = hex(a.key);
    const key = outboxStorageKey(ownKey, node);
    const draft = `${networkId}/new`;
    await client.sendTo("s1", "accepted", [], false, node);
    await client.sendTo("s1", "pending", [], false, node);
    await client.network!.node(node)!.outbox!.drain();
    await client.selectNode(hex(b.key));
    const rows = JSON.parse(storage.kept.get(key)!);
    rows[1].status = "pending";
    const raw = JSON.stringify(rows);
    storage.kept.set(key, raw);
    // Stop removal after the marker but before the original array can be read.
    storage.blockRead(key);
    machines.shift();
    await resumed({ client, cluster });
    await beingStored(key);
    await client.close();
    expect(storage.kept.get(key)).toBe(raw);

    machines.unshift(a);
    storage.blockRead();
    storage.failDrafts(true);
    client = await openStored(cluster);
    expect(client.drafts.take(draft)?.value).toEqual([{ text: "pending" }]);
    expect(storage.kept.has(key)).toBe(true);
    await client.close();

    // This time the draft is durable, but the original array still cannot be erased.
    storage.failDrafts(false);
    storage.blockOutbox(key);
    client = await openStored(cluster);
    expect(storage.kept.get("native-drafts:removed")).toContain("pending");
    await client.close();
    storage.blockOutbox();
    client = await openStored(cluster);
    expect(client.drafts.take(draft)?.value).toEqual([{ text: "pending" }]);
    expect(storage.kept.has(key)).toBe(false);
    expect(cluster.connections.slice(1).flatMap(({ sent }) => sent)).toEqual([]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

test("an interrupted explicit discard never restores the old text as a draft", async () => {
  const a = machine(1, { s1: "One" });
  const storage = slowStorage();
  const cluster = install([a]);
  let client = await openStored(cluster);
  try {
    const { ownKey, networkId } = client.snapshot;
    const node = hex(a.key);
    const key = outboxStorageKey(ownKey, node);
    await client.sendTo("s1", "discarded", [], false, node);
    await client.close();
    const rows = JSON.parse(storage.kept.get(key)!);
    rows[0].status = "pending";
    storage.kept.set(key, JSON.stringify(rows));
    storage.blockOutbox(key);
    await clearOutboxStorage(ownKey, node);
    storage.blockOutbox();
    client = await openStored(cluster);
    expect(client.drafts.take(`${networkId}/new`)).toBe(undefined);
    expect(storage.kept.has(key)).toBe(false);
    expect(cluster.connections[1]!.sent).toEqual([]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

test("a removed outbox that resisted deletion and replacement cannot replay after restart", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { other: "Elsewhere" });
  const machines = [a, b];
  const storage = slowStorage();
  let opened = await paired(machines);
  try {
    const { client } = opened;
    const { ownKey, networkId } = client.snapshot;
    const node = hex(a.key);
    const key = outboxStorageKey(ownKey, node);
    await client.sendTo("s1", "old", [], false, node);
    await client.network!.node(node)!.outbox!.drain();
    await client.selectNode(hex(b.key));
    const rows = JSON.parse(storage.kept.get(key)!);
    rows[0].status = "pending";
    const pending = JSON.stringify(rows);
    storage.kept.set(key, pending);
    storage.blockOutbox(key);
    machines.shift();
    await resumed(opened);
    await beingStored(key);
    expect(storage.kept.get(key)).toBe(pending);
    expect(client.drafts.take(`${networkId}/new`)?.value[0]?.text).toBe("old");
    await client.close();
    opened.cluster.restore();

    // Simulate a fresh process: clear any in-memory block, then restore only the disk image.
    const disk = new Map(storage.kept);
    storage.blockOutbox();
    await clearOutboxStorage(ownKey, node);
    for (const [key, value] of disk) storage.kept.set(key, value);
    storage.blockOutbox(key);
    machines.unshift(a);
    opened = await paired(machines);
    const next = opened.client;
    const target = next.network!.node(node)!;
    await expect(target.ensureOutbox()).rejects.toThrow("could not be cleared");
    expect(opened.cluster.connections[0]!.sent).toEqual([]);
    expect(storage.kept.get(key)).toBe(pending);
    storage.blockOutbox();
    await target.ensureOutbox();
    expect(storage.kept.has(key)).toBe(false);
    expect(next.drafts.take(`${networkId}/new`)?.value).toEqual([{ text: "old" }]);
    expect(unsent(next)).toEqual([]);
    expect(opened.cluster.connections[0]!.sent).toEqual([]);
    await next.sendTo("s1", "new", [], false, node);
    expect(opened.cluster.connections[0]!.sent).toEqual([`${node}:resume`]);
  } finally {
    await opened.client.close();
    opened.cluster.restore();
    storage.restore();
  }
});

test("removal while offline recovers only unsent text, even for an inactive Node", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { other: "Elsewhere" });
  const machines = [a, b];
  const storage = slowStorage();
  const opened = await paired(machines);
  const { client, cluster } = opened;
  try {
    const { ownKey, networkId } = client.snapshot;
    const node = hex(a.key);
    const key = outboxStorageKey(ownKey, node);
    await client.sendTo("s1", "old", [], false, node);
    await toldOn();
    await client.selectNode(hex(b.key));
    const rows = JSON.parse(storage.kept.get(key)!);
    rows[0].status = "pending";
    storage.kept.set(key, JSON.stringify(rows));
    machines.shift();
    await resumed(opened);
    expect(storage.kept.has(key)).toBe(false);
    machines.unshift(a);
    cluster.roster();
    await client.selectNode(node);
    await toldOn();
    expect(unsent(client)).toEqual([]);
    expect(cluster.connections[1]!.sent).toEqual([]);
    expect(client.drafts.take(`${networkId}/new`)?.value[0]?.text).toBe("old");
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

test("roster loss keeps the queued and persisting text once without releasing files or sends", async () => {
  const a = machine(1, { s1: "One" });
  const machines = [a, machine(2, { other: "Elsewhere" })];
  const storage = slowStorage();
  const { client, cluster } = await paired(machines);
  try {
    const { networkId: network, nodeId: node } = client.snapshot;
    const queue = localSendsFor(client);
    storage.hold();
    for (const text of ["persisting", "queued"]) {
      queue.enqueue({
        network,
        node,
        session: "s1",
        text,
        files: [],
        parts: [{ text }],
        attachments: new Map(),
        steer: false,
        talk: false,
        send: (entry) => client.sendTo("s1", text, [], false, node, undefined, entry.id),
      });
    }
    await toldOn();
    machines.shift();
    cluster.roster();
    storage.go();
    await toldOn();
    await toldOn();
    expect(
      client.drafts
        .take(`${network}/new`)
        ?.value.map((p) => p.text)
        .join(""),
    ).toBe("persisting\n\nqueued");
    expect(queue.forScope(network, node, "s1")).toEqual([]);
    expect(cluster.connections[0]!.sent).toEqual([]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

test("a Node being forgotten while its messages wait to be read sends none", async () => {
  const a = machine(1, { s1: "One" });
  const machines = [a, machine(2, { other: "Elsewhere" })];
  const storage = slowStorage();
  const { client, cluster } = await paired(machines);
  try {
    const node = hex(a.key);
    storage.hold();
    const first = outcome(client.sendTo("s1", "M0", [], false, node));
    await toldOn();
    machines.shift();
    cluster.roster();
    machines.unshift(a);
    cluster.roster();
    await client.selectNode(node);
    await toldOn();
    client.network!.node(node)!.forbidOutbox();
    storage.go();
    expect(await first).toBe("sent");
    await toldOn();
    expect(cluster.connections[0]!.sent).toEqual([]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

test("forgetting after a resume that failed leaves no Node's messages stored", async () => {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { other: "Elsewhere" });
  const storage = slowStorage();
  const opened = await paired([a, b]);
  const { client, cluster } = opened;
  try {
    await resumed(opened);
    for (const { key } of [a, b])
      storage.kept.set(outboxStorageKey(client.snapshot.ownKey, hex(key)), "[]");
    cluster.fail("open");
    await client.resume();
    await client.forget();
    expect([...storage.kept.keys()]).toEqual([]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});
