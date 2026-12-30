import { Storage } from "nsh";
import { expect, test } from "nsh/test";
import { storedDrafts } from "../draft-box.ts";
import { localSendsFor } from "../local-sends.ts";
import { installFakeClock } from "./blackhole-remote.ts";
import { NativeClient } from "./client.ts";
import { clearOutboxStorage, outboxStorageKey } from "./node-store.ts";
import { hex, Outbox } from "./outbox.ts";
import { beingStored } from "./outbox-storing.ts";
import { install, machine, paired, resumed } from "./resume-machines.ts";
import { STORE_TIMEOUT_MS } from "./timeout.ts";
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
  const faults: {
    read?: (key: string) => void | Promise<void>;
    write?: (key: string, value: string) => boolean;
  } = {};
  let blocked: string | undefined;
  let unreadable: string | undefined;
  Object.assign(Storage, {
    getItem: async (key: string) => {
      const waiting = faults.read?.(key);
      if (key === unreadable) throw new Error("Outbox read failed.");
      if (writing.has(key)) early++;
      const value = kept.get(key) ?? null;
      if (waiting) await waiting;
      return value;
    },
    setItem: async (key: string, value: string) => {
      if (key === blocked || faults.write?.(key, value)) throw new Error("Outbox write failed.");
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
    faults,
    holdRead(key: string) {
      let reading!: () => void;
      const started = new Promise<void>((resolve) => {
        reading = resolve;
      });
      let release!: () => void;
      const blocked = new Promise<void>((resolve) => {
        release = resolve;
      });
      faults.read = (name) => {
        if (name !== key) return;
        faults.read = undefined;
        reading();
        return blocked;
      };
      return { started, release };
    },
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
  let client = await openStored(cluster);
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
    expect(Outbox.saved(storage.kept.get(key)!).map((m) => m.text)).toEqual(["unsent"]);
    await client.close();

    machines.unshift(a);
    client = await openStored(cluster);
    expect(text()).toBe("unsent\n\nexisting");
    expect(Outbox.saved(storage.kept.get(key)!).map((m) => m.text)).toEqual(["unsent"]);
    expect(unsent(client)).toEqual([]);
    storage.failDrafts(false);
    await client.drafts.flush();
    await client.close();
    client = await openStored(cluster);
    expect(text()).toBe("unsent\n\nexisting");
    expect(storage.kept.has(key)).toBe(false);
    expect(cluster.connections.map(({ sent }) => sent)).toEqual([[], [], []]);
  } finally {
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

// Leave the last message pending on disk while another Node is active.
async function inactive() {
  const a = machine(1, { s1: "One" });
  const b = machine(2, { other: "Elsewhere" });
  const machines = [a, b];
  const storage = slowStorage();
  const cluster = install(machines);
  let client = await openStored(cluster);
  const { ownKey, networkId, nodeId: node } = client.snapshot;
  const key = outboxStorageKey(ownKey, node);
  const draft = () => client.drafts.take(`${networkId}/new`)?.value;
  const sent = () => cluster.connections.slice(1).flatMap(({ sent }) => sent);
  await client.sendTo("s1", "accepted", [], false, node);
  await client.sendTo("s1", "pending", [], false, node);
  await client.network!.node(node)!.outbox!.drain();
  await client.selectNode(hex(b.key));
  const rows = JSON.parse(storage.kept.get(key)!);
  rows[1].status = "pending";
  const raw = JSON.stringify(rows);
  storage.kept.set(key, raw);
  return {
    get client() {
      return client;
    },
    storage,
    key,
    raw,
    draft,
    node,
    ownKey,
    sent,
    cluster,
    check(text?: string) {
      expect(sent()).toEqual([]);
      expect(draft()).toEqual(text ? [{ text }] : undefined);
      expect(storage.kept.has(key)).toBe(false);
      expect(storage.kept.has(`removed:${key}`)).toBe(false);
    },
    async remove() {
      machines.shift();
      await resumed({ client, cluster });
      await beingStored(key);
      machines.unshift(a);
    },
    removeNow() {
      machines.shift();
      cluster.roster();
    },
    async rejoin() {
      if (!machines.includes(a)) machines.unshift(a);
      cluster.roster();
      await client.selectNode(node);
      await client.network!.node(node)!.ensureOutbox();
      return client;
    },
    async restart(blockErase = false, absent = false) {
      if (absent) {
        machines.shift();
        cluster.device.node = b.key;
      }
      // A crash does not flush drafts on the way out.
      const disk = new Map(storage.kept);
      await client.close();
      storage.blockOutbox();
      await clearOutboxStorage(ownKey, node);
      storage.kept.clear();
      for (const [k, value] of disk) storage.kept.set(k, value);
      if (blockErase) storage.blockOutbox(key);
      client = await openStored(cluster);
      return client;
    },
    async close() {
      await client.close();
      storage.restore();
      cluster.restore();
    },
  };
}

function removalTest(
  name: string,
  run: (f: Awaited<ReturnType<typeof inactive>>) => Promise<void>,
) {
  test(name, async () => {
    const f = await inactive();
    try {
      await run(f);
    } finally {
      await f.close();
    }
  });
}

removalTest(
  "a legacy removed message survives upgrade and interrupted cleanup exactly once",
  async (f) => {
    const { storage, key } = f;
    const removed = "a".repeat(26);
    storage.kept.set(key, JSON.stringify({ removed, text: "legacy" }));
    await f.restart(true);
    expect(f.draft()).toEqual([{ text: "legacy" }]);
    expect(storage.kept.get("native-drafts:removed")).toContain(removed);
    expect(storage.kept.has(key)).toBe(true);
    await f.restart();
    f.check("legacy");
    await f.restart();
    f.check("legacy");
  },
);

removalTest(
  "an interrupted removal restores only unsent text once before clearing the outbox",
  async (f) => {
    const { storage, key, raw } = f;
    storage.blockRead(key);
    await f.remove();
    expect(storage.kept.get(key)).toBe(raw);

    storage.blockRead();
    storage.failDrafts(true);
    await f.restart();
    expect(f.draft()).toEqual([{ text: "pending" }]);
    expect(storage.kept.has(key)).toBe(true);

    storage.failDrafts(false);
    await f.restart(true);
    expect(storage.kept.get("native-drafts:removed")).toContain("pending");
    await f.restart();
    f.check("pending");
  },
);

removalTest("readmission recovers text after all writes failed", async (f) => {
  const { storage, key } = f;
  storage.faults.write = () => true;
  storage.blockOutbox(key);
  await f.remove();
  expect(storage.kept.get(key)).toBe(f.raw);
  expect(storage.kept.has(`removed:${key}`)).toBe(false);
  expect(f.client.snapshot.error).toContain("could not be saved");
  storage.faults.write = undefined;
  storage.blockOutbox();
  await f.rejoin();
  f.check("pending");
  expect(storage.kept.get("native-drafts:removed")).toContain("pending");
});

removalTest("when every write fails a deletable command cannot replay after restart", async (f) => {
  f.storage.faults.write = () => true;
  await f.remove();
  expect(f.client.snapshot.error).toContain("could not be saved");
  expect(f.storage.kept.has(f.key)).toBe(false);
  f.storage.faults.write = undefined;
  await f.restart();
  f.check();
});

removalTest("a restart cannot replay a read-only but deletable outbox", async (f) => {
  const { storage, key } = f;
  storage.faults.write = (k) => k === key || k === `removed:${key}`;
  await f.remove();
  storage.faults.write = undefined;
  await f.restart();
  f.check("pending");
});

removalTest("a saved draft prevents replay after both marking and deleting failed", async (f) => {
  const { storage, key } = f;
  storage.faults.write = (k) => k === `removed:${key}`;
  storage.blockOutbox(key);
  await f.remove();
  expect(storage.kept.get(key)).toBe(f.raw);
  expect(storage.kept.has(`removed:${key}`)).toBe(false);
  expect(storage.kept.get("native-drafts:removed")).toContain("pending");
  storage.faults.write = undefined;

  const next = await f.restart();
  f.check("pending");
  expect(unsent(next)).toEqual([]);
});

removalTest(
  "consuming the recovered draft does not authorize replay after a failed erase",
  async (f) => {
    const { storage, key } = f;
    storage.faults.write = (k) => k === `removed:${key}`;
    storage.blockOutbox(key);
    await f.remove();
    expect(storage.kept.get(key)).toBe(f.raw);
    expect(storage.kept.has(`removed:${key}`)).toBe(false);
    expect(storage.kept.get("native-drafts:removed")).toContain("pending");
    storage.faults.write = undefined;

    const drafts = f.client.drafts;
    drafts.sending(`${f.client.snapshot.networkId}/new`)();
    await drafts.flush();
    expect(storage.kept.get("native-drafts:removed")).toBe("[]");
    expect(storage.kept.get(key)).toBe(f.raw);
    const next = await f.restart();
    f.check();
    expect(unsent(next)).toEqual([]);
  },
);

for (const marker of ["index", "discard", "1"]) {
  removalTest(
    `a second removal keeps new queued text after a failed erase (${marker})`,
    async (f) => {
      const { storage, key, node, client } = f;
      const index = `removals:${f.ownKey}`;
      storage.blockOutbox(key);
      await f.remove();
      storage.blockOutbox();
      if (marker !== "index") {
        storage.kept.delete(index);
        storage.kept.set(`removed:${key}`, marker);
      } else {
        const previous = Outbox.saved(f.raw).find((row) => row.text === "pending")!.sentId!;
        const saved = JSON.parse(storage.kept.get(index)!)[node];
        expect(new Map(saved.messages).get(previous)).toBe("");
        expect(storage.kept.get(index)!.includes("pending")).toBe(false);
      }
      if (marker !== "1") {
        client.drafts.sending(`${client.snapshot.networkId}/new`)();
        await client.drafts.flush();
      }
      const read = storage.holdRead(index);
      const opened = f.rejoin().then(
        () => true,
        () => false,
      );
      try {
        await read.started;
        localSendsFor(client).enqueue({
          network: client.snapshot.networkId,
          node,
          session: "s1",
          text: "second admission",
          parts: [{ text: "second admission" }],
          files: [],
          attachments: new Map(),
          steer: false,
          talk: false,
          send: (entry) => client.sendTo("s1", entry.text, [], false, node, undefined, entry.id),
        });
        await toldOn();
        if (marker === "1") {
          storage.faults.write = (k) => k === index;
          storage.failDrafts(true);
        }
        f.removeNow();
        expect(await opened).toBe(false);
        await beingStored(key);
        if (marker === "1") {
          expect(storage.kept.has(index)).toBe(false);
          expect(storage.kept.get(key)).toContain("second admission");
          const draft = storage.kept.get("native-drafts:removed")!;
          expect(draft.includes("second admission")).toBe(false);
          read.release();
          storage.faults.write = undefined;
          storage.failDrafts(false);
          await f.restart();
          await f.rejoin();
          expect(f.draft()).toEqual([
            { text: "second admission" },
            { text: "\n\n" },
            { text: "pending" },
          ]);
          expect(f.sent()).toEqual([]);
          expect(storage.kept.has(key)).toBe(false);
          expect(storage.kept.has(`removed:${key}`)).toBe(false);
        } else f.check("second admission");
      } finally {
        read.release();
      }
    },
  );
}

removalTest("a refused cleanup rewrite does not start a retry loop", async (f) => {
  const { storage, key } = f;
  storage.failDrafts(true);
  await f.remove();
  storage.failDrafts(false);
  storage.blockOutbox(key);
  let attempts = 0;
  storage.faults.write = (k) => {
    if (k !== `removals:${f.ownKey}`) return false;
    attempts++;
    return true;
  };
  const clock = installFakeClock(Date.now());
  try {
    await expect(f.rejoin()).rejects.toThrow("could not be cleared");
    await clock.advance(1000);
    await beingStored(key);
    expect(attempts).toBe(1);
    expect(f.sent()).toEqual([]);
  } finally {
    clock.restore();
  }
});

removalTest("a missing Node's checkpoint stays untouched until it returns", async (f) => {
  const { storage, key } = f;
  const index = `removals:${f.ownKey}`;
  storage.failDrafts(true);
  await f.remove();
  const checkpoint = storage.kept.get(index)!;
  expect(checkpoint).toContain("pending");
  storage.failDrafts(false);
  await f.restart(false, true);
  expect(f.draft()).toBeUndefined();
  expect(storage.kept.get(index)).toBe(checkpoint);
  expect(storage.kept.get(key)).toBe(f.raw);
  await f.rejoin();
  f.check("pending");
});

for (const failures of [2, 3]) {
  removalTest(`unread index and marker during removal do not replay: ${failures}`, async (f) => {
    const { key, storage } = f;
    const index = `removals:${f.ownKey}`;
    await resumed(f);
    let indexReads = 0;
    let markerReads = 0;
    storage.faults.read = (k) => {
      if (k === index && ++indexReads <= failures) throw new Error("Index read failed.");
      if (k === `removed:${key}` && ++markerReads === 1) throw new Error("Marker read failed.");
    };
    f.removeNow();
    await beingStored(key);
    expect(indexReads >= failures).toBe(true);
    expect(markerReads).toBe(1);
    storage.faults.read = undefined;
    await f.rejoin();
    f.check("pending");
  });
}

for (const timing of ["before checkpoint", "after checkpoint", "forget", "revoke"]) {
  removalTest(`reconnect during removal of an absent Node: ${timing}`, async (f) => {
    const { client, cluster, key, storage } = f;
    const index = `removals:${f.ownKey}`;
    // Leave the inactive Node's pending copy on disk, without a live writer.
    await resumed(f);
    const active = client.snapshot.nodeId;
    const read = storage.holdRead(key);
    try {
      f.removeNow();
      await read.started;
      client.suspend();
      if (timing === "after checkpoint") {
        read.release();
        await beingStored(key);
        expect(storage.kept.get(index)).toContain("pending");
      }
      await resumed(f);
      expect(client.snapshot.nodeId).toBe(active);
      expect(client.network!.node(f.node)).toBeUndefined();
      if (timing === "forget" || timing === "revoke") {
        const ended = timing === "forget" ? client.forget() : cluster.revoke();
        read.release();
        await ended;
        await beingStored(key);
        expect(client.snapshot.phase).toBe("unpaired");
        expect(storage.kept.has(index)).toBe(false);
        f.check();
        return;
      }
      read.release();
      await beingStored(key);
      expect(storage.kept.has(index)).toBe(false);
      expect(storage.kept.get("native-drafts:removed")).toContain("pending");
      f.check("pending");
      await resumed(f);
      await beingStored(key);
      f.check("pending");
    } finally {
      read.release();
    }
  });
}

for (const end of ["close", "disconnect"]) {
  removalTest(
    `a removal read finishing after ${end} cannot replace another client's draft`,
    async (f) => {
      const { storage, client, key } = f;
      const read = storage.holdRead(key);
      const removing = f.remove();
      try {
        await read.started;
        if (end === "close") await client.close();
        else client.suspend();
        const next = storedDrafts("removed");
        await next.loaded;
        next.keep("elsewhere", [{ text: "later" }], new Map());
        await next.flush();
        const saved = storage.kept.get("native-drafts:removed");
        expect(saved).toContain("later");
        read.release();
        await removing;
        expect(storage.kept.get("native-drafts:removed")).toBe(saved);
        expect(storage.kept.get(`removals:${f.ownKey}`)).toContain("pending");
        expect(storage.kept.get(key)).toBe(f.raw);
      } finally {
        read.release();
        await removing;
      }
    },
  );
}

removalTest("closing during a returning Node's draft write keeps its checkpoint", async (f) => {
  const { storage, client, key } = f;
  storage.failDrafts(true);
  await f.remove();
  storage.failDrafts(false);
  storage.hold();
  let started = false;
  storage.faults.write = (name) => {
    if (name === "native-drafts:removed") started = true;
    return false;
  };
  const opening = f.rejoin().catch(() => {});
  try {
    await toldOn();
    expect(started).toBe(true);
    const closing = client.close();
    storage.go();
    await closing;
    await opening;
    await beingStored(key);
    expect(storage.kept.get("native-drafts:removed")).toContain("pending");
    expect(storage.kept.get(`removals:${f.ownKey}`)).toContain("pending");
    expect(storage.kept.get(key)).toBe(f.raw);
    expect(f.sent()).toEqual([]);
  } finally {
    storage.go();
  }
});

removalTest(
  "an unreadable draft file leaves the old draft and the returning Node intact",
  async (f) => {
    const { storage, key, client } = f;
    const file = "native-drafts:removed";
    const other = `${client.snapshot.networkId}/${client.snapshot.nodeId}/other`;
    client.drafts.keep(other, [{ text: "existing" }], new Map());
    await client.drafts.flush();
    const saved = storage.kept.get(file);
    storage.failDrafts(true);
    await f.remove();
    storage.failDrafts(false);
    const index = `removals:${f.ownKey}`;
    const checkpoint = storage.kept.get(index);
    storage.blockRead(file);
    const next = await f.restart();
    expect(storage.kept.get(file)).toBe(saved);
    expect(storage.kept.get(index)).toBe(checkpoint);
    expect(storage.kept.get(key)).toBe(f.raw);
    expect(f.draft()).toBeUndefined();
    storage.blockRead();
    const target = next.network!.node(f.node)!;
    const read = storage.holdRead(file);
    const turn = toldOn();
    const clock = installFakeClock(Date.now());
    try {
      const retry = expect(target.ensureOutbox()).rejects.toThrow("could not be saved");
      await turn;
      await clock.advance(STORE_TIMEOUT_MS);
      await retry;
      expect(storage.kept.get(index)).toBe(checkpoint);
      expect(storage.kept.get(file)).toBe(saved);
      clock.restore();
      await target.ensureOutbox();
      expect(next.drafts.take(other)?.value).toEqual([{ text: "existing" }]);
      next.drafts.sending(other)();
      await next.drafts.flush();
      read.release();
      await toldOn();
      expect(next.drafts.take(other)).toBeUndefined();
    } finally {
      clock.restore();
      read.release();
    }
    f.check("pending");
  },
);

removalTest("a returning Node retries a failed draft load and keeps newer edits", async (f) => {
  const { storage, client } = f;
  const file = "native-drafts:removed";
  const draft = `${client.snapshot.networkId}/new`;
  client.drafts.keep(draft, [{ text: "older" }], new Map());
  await client.drafts.flush();
  storage.failDrafts(true);
  await f.remove();
  storage.failDrafts(false);
  let reads = 0;
  storage.faults.read = (key) => {
    if (key === file && ++reads === 1) throw new Error("Draft read failed");
  };
  const reopened = await f.restart(false, true);
  expect(reads).toBe(1);
  reopened.drafts.keep(draft, [{ text: "newer" }], new Map());
  await f.rejoin();
  expect(reads).toBe(2);
  expect(f.draft()).toEqual([{ text: "pending" }, { text: "\n\n" }, { text: "newer" }]);
  expect(storage.kept.get(file)!.includes("older")).toBe(false);
  expect(f.sent()).toEqual([]);
  await reopened.sendTo("s1", "new", [], false, f.node);
  expect(f.sent()).toEqual([`${f.node}:resume`]);
});

removalTest("handled IDs need no draft reread to reopen the outbox", async (f) => {
  f.storage.blockOutbox(f.key);
  await clearOutboxStorage(f.ownKey, f.node);
  let reads = 0;
  f.storage.faults.read = (key) => {
    if (key !== "native-drafts:removed") return;
    reads++;
    throw new Error("Draft read failed");
  };
  const next = await f.restart();
  await next.network!.node(f.node)!.ensureOutbox();
  expect(reads).toBe(1);
  f.check();
});

for (const ending of ["forget", "revoke"]) {
  removalTest(
    `${ending} consumes a late list of absent Nodes before the same key reopens`,
    async (f) => {
      const { storage, key, cluster } = f;
      const index = `removals:${f.ownKey}`;
      storage.failDrafts(true);
      await f.remove();
      const client = await f.restart(false, true);
      storage.failDrafts(false);
      expect(client.network!.node(f.node)).toBeUndefined();
      expect(storage.kept.get(index)).toContain("pending");
      const read = storage.holdRead(index);
      const turn = toldOn();
      const clock = installFakeClock(Date.now());
      try {
        const ended = ending === "forget" ? client.forget() : cluster.revoke();
        await read.started;
        await turn;
        await clock.advance(STORE_TIMEOUT_MS + 1);
        await clock.advance(0);
        expect(client.snapshot.phase).toBe("unpaired");
        await ended;
        clock.restore();
        const count = cluster.connections.length;
        const restoring = client.restore();
        await toldOn();
        expect(cluster.connections.length).toBe(count);
        read.release();
        await restoring;
        const connection = cluster.connections.at(-1)!;
        connection.link();
        connection.tell();
        await beingStored(key);
        expect(storage.kept.has(index)).toBe(false);
        f.check();
        await f.rejoin();
        await client.sendTo("s1", "new", [], false, f.node);
        await client.network!.node(f.node)!.outbox!.drain();
        expect(Outbox.saved(storage.kept.get(key)!).map((row) => row.text)).toEqual(["new"]);
      } finally {
        clock.restore();
        read.release();
      }
    },
  );
}

removalTest("a stalled removal lookup cannot block readmission or erase a new send", async (f) => {
  const { storage, key, cluster } = f;
  await f.remove();
  const client = await f.restart(false, true);
  const index = `removals:${f.ownKey}`;
  storage.kept.set(index, JSON.stringify({ [f.node]: { messages: [] } }));
  const read = storage.holdRead(index);
  cluster.revoke();
  await read.started;
  await toldOn();
  const count = cluster.connections.length;
  const attaching = toldOn();
  const clock = installFakeClock(Date.now());
  try {
    const restoring = client.restore();
    await attaching;
    await clock.advance(STORE_TIMEOUT_MS - 1);
    expect(cluster.connections.length).toBe(count);
    await clock.advance(1);
    clock.restore();
    await restoring;
    expect(cluster.connections.length).toBe(count + 1);
    const connection = cluster.connections.at(-1)!;
    connection.link();
    connection.tell();
    await f.rejoin();
    await client.sendTo("s1", "new", [], false, f.node);
    await client.network!.node(f.node)!.outbox!.drain();
    const saved = storage.kept.get(key)!;
    expect(Outbox.saved(saved).map((row) => row.text)).toEqual(["new"]);
    read.release();
    await toldOn();
    await beingStored(key);
    expect(storage.kept.get(key)).toBe(saved);
  } finally {
    clock.restore();
    read.release();
  }
});

removalTest("a marked outbox retries a timed-out read and ignores its late result", async (f) => {
  await f.remove();
  const { kept } = f.storage;
  kept.set(`removed:${f.key}`, "1");
  kept.set(f.key, f.raw);
  const read = f.storage.holdRead(f.key);
  const clock = installFakeClock(Date.now());
  try {
    const attempt = expect(f.rejoin()).rejects.toThrow("in time");
    await read.started;
    await clock.advance(10_000);
    await attempt;
    await clock.advance(500);
    await beingStored(f.key);
    await clock.advance(0);
    f.check("pending");
    expect(!!f.client.network!.node(f.node)!.outbox).toBe(true);
    await f.client.sendTo("s1", "new", [], false, f.node);
    await f.client.network!.node(f.node)!.outbox!.drain();
    const next = kept.get(f.key);
    expect(!!next).toBe(true);
    read.release();
    await clock.advance(0);
    expect(kept.get(f.key)).toBe(next);
  } finally {
    read.release();
    clock.restore();
  }
});

removalTest(
  "forget can leave a blocked upgrade while readmission waits for its writer",
  async (f) => {
    await f.remove();
    const { key, storage, ownKey, client } = f;
    storage.kept.set(key, JSON.stringify({ removed: "b".repeat(26), text: "legacy" }));
    const set = Storage.setItem;
    let writing!: () => void;
    const started = new Promise<void>((resolve) => {
      writing = resolve;
    });
    let release!: () => void;
    const blocked = new Promise<void>((resolve) => {
      release = resolve;
    });
    Storage.setItem = async (name: string, value: string) => {
      if (name === `removals:${ownKey}` || name === `removed:${key}`) {
        Storage.setItem = set;
        writing();
        await blocked;
      }
      await set(name, value);
    };
    const nextTurn = toldOn();
    const clock = installFakeClock(Date.now());
    try {
      const opening = f.rejoin().then(
        () => true,
        () => false,
      );
      await started;
      const forgetting = client.forget();
      await nextTurn;
      await clock.advance(STORE_TIMEOUT_MS);
      await clock.advance(0);
      expect(client.snapshot.phase).toBe("unpaired");
      await forgetting;
      expect(await opening).toBe(false);
      expect(!!beingStored(key)).toBe(true);
      clock.restore();
      await client.restore();
      const connection = f.cluster.connections.at(-1)!;
      connection.link();
      connection.tell();
      await client.selectNode(f.node);
      const node = client.network!.node(f.node)!;
      expect(node.outbox).toBeUndefined();
      release();
      await node.ensureOutbox();
      f.check();
      await client.sendTo("s1", "new", [], false, f.node);
      await node.outbox!.drain();
      expect(Outbox.saved(storage.kept.get(key)!).map((m) => m.text)).toEqual(["new"]);
    } finally {
      release();
      clock.restore();
      Storage.setItem = set;
      await beingStored(key);
    }
  },
);

removalTest(
  "forget times out before committing a clear behind a recovery draft write",
  async (f) => {
    const { client, storage, key } = f;
    const write = Storage.setItem;
    let writing!: () => void;
    const started = new Promise<void>((resolve) => {
      writing = resolve;
    });
    let release!: () => void;
    const blocked = new Promise<void>((resolve) => {
      release = resolve;
    });
    let deleted = false;
    client.store.clear = async () => {
      deleted = true;
    };
    Storage.setItem = async (name: string, value: string) => {
      if (name === "native-drafts:removed" && value.includes("pending")) {
        writing();
        await blocked;
      }
      await write(name, value);
    };
    const removing = f.remove();
    await started;
    const next = toldOn();
    const clock = installFakeClock(Date.now());
    try {
      const refused = expect(client.forget()).rejects.toThrow("not forgotten");
      client.suspend();
      await next;
      await clock.advance(STORE_TIMEOUT_MS);
      await refused;
      expect(deleted).toBe(false);
      client.drafts.keep(`${client.snapshot.networkId}/new`, [{ text: "new" }], new Map());
    } finally {
      clock.restore();
      release();
      Storage.setItem = write;
      await removing;
      await beingStored(key);
    }
    await client.drafts.flush();
    expect(storage.kept.get("native-drafts:removed")).toContain("new");
  },
);

for (const fails of [true, false])
  removalTest(
    `forget during recovery ${fails ? "keeps the text if identity deletion fails" : "discards the text after identity deletion"}`,
    async (f) => {
      const { client, storage, key } = f;
      storage.blockRead(key);
      await f.remove();
      storage.blockRead();
      if (fails)
        client.store.clear = async () => {
          throw new Error("Identity deletion failed");
        };
      let forgetting!: Promise<void>;
      storage.faults.read = (k) => {
        if (k !== key) return;
        storage.faults.read = undefined;
        forgetting = client.forget();
      };
      const opened = await f.rejoin().then(
        () => true,
        () => false,
      );
      expect(opened).toBe(false);
      if (fails) {
        await expect(forgetting).rejects.toThrow("Identity deletion failed");
        await client.resumed();
        await f.rejoin();
        f.check("pending");
        await f.restart();
        f.check("pending");
      } else {
        await forgetting;
        expect(client.snapshot.phase).toBe("unpaired");
        f.check();
      }
    },
  );

for (const ending of ["forget", "revoke"] as const)
  for (const stage of ["storing", "reading"] as const)
    test(`${ending} discards the text of a removed machine still ${stage}`, async () => {
      const kept = machine(2, { other: "Elsewhere" });
      const gone = machine(1, { s1: "One" });
      const machines = [kept, gone];
      const storage = slowStorage();
      const cluster = install(machines);
      const client = await openStored(cluster);
      try {
        const node = hex(gone.key);
        const key = outboxStorageKey(client.snapshot.ownKey, node);
        const draft = `${client.snapshot.networkId}/new`;
        await client.selectNode(node);
        await client.sendTo("s1", "text", [], false, node);
        await client.network!.node(node)!.outbox!.drain();
        let release!: () => void;
        if (stage === "storing") {
          storage.hold();
          release = storage.go;
          void outcome(client.sendTo("s1", "late", [], false, node));
        } else {
          const read = Storage.getItem;
          const blocked = new Promise<void>((resolve) => {
            release = resolve;
          });
          Storage.getItem = async (k: string) => {
            if (k === key) await blocked;
            return read(k);
          };
        }
        await toldOn();
        // Removal must reach a machine that is not the one on screen.
        await client.selectNode(hex(kept.key));
        machines.pop();
        cluster.roster();
        await toldOn();
        let ended: Promise<void> | undefined;
        if (ending === "forget") ended = client.forget();
        else cluster.revoke();
        // Enough turns for either to finish if it does not wait for this machine.
        for (let turn = 0; turn < 20; turn++) await toldOn();
        release();
        await ended;
        await beingStored(key);
        expect(client.snapshot.phase).toBe("unpaired");
        expect(client.drafts.take(draft)).toBe(undefined);
        expect(storage.kept.has(key)).toBe(false);
        expect(storage.kept.has(`removed:${key}`)).toBe(false);
      } finally {
        await client.close();
        storage.restore();
        cluster.restore();
      }
    });

removalTest("another removal waits for an unreadable discard marker", async (f) => {
  const { storage, key } = f;
  const marker = `removed:${key}`;
  storage.kept.set(marker, "discard");
  storage.blockRead(marker);
  await f.remove();
  expect(f.draft()).toBe(undefined);
  expect(storage.kept.get(marker)).toBe("discard");
  expect(storage.kept.get(key)).toBe(f.raw);
  storage.blockRead();
  await f.restart();
  f.check();
});

removalTest("an unreadable discard marker survives a failed removal checkpoint", async (f) => {
  const { storage, key } = f;
  const marker = `removed:${key}`;
  storage.kept.set(marker, "discard");
  storage.blockRead(marker);
  storage.blockOutbox(`removals:${f.ownKey}`);
  await f.remove();
  expect(storage.kept.get(marker)).toBe("discard");
  storage.blockRead();
  await f.restart();
  f.check();
});

for (const fault of ["index read", "legacy checkpoint", "outbox read", "marker read"]) {
  removalTest(`whole-outbox discard survives a failed ${fault}`, async (f) => {
    const { storage, key, ownKey, node } = f;
    const index = `removals:${ownKey}`;
    const marker = `removed:${key}`;
    if (fault === "legacy checkpoint") {
      storage.kept.set(key, JSON.stringify({ removed: "a".repeat(26), text: "legacy" }));
      storage.blockOutbox(index);
    } else if (fault === "index read") {
      storage.blockRead(index);
    } else {
      storage.blockRead(fault === "outbox read" ? key : marker);
      // Leave the disk as it was just before the old outbox could be erased.
      storage.blockOutbox(key);
    }
    const original = storage.kept.get(key);
    await clearOutboxStorage(ownKey, node);
    expect(storage.kept.get(key)).toBe(original);
    expect(storage.kept.get(marker)).toBe("discard");
    storage.blockRead();
    await f.restart();
    f.check();
  });
}

removalTest("an interrupted explicit discard never restores the old text as a draft", async (f) => {
  f.storage.blockOutbox(f.key);
  await clearOutboxStorage(f.ownKey, f.node);
  expect(f.storage.kept.get(f.key)).toBe(f.raw);
  await f.restart();
  f.check();
});

removalTest(
  "a removed outbox that resisted deletion and replacement cannot replay after restart",
  async (f) => {
    const { storage, key, node, raw } = f;
    storage.blockOutbox(key);
    await f.remove();
    expect(storage.kept.get(key)).toBe(raw);
    expect(f.draft()).toEqual([{ text: "pending" }]);

    const next = await f.restart(true);
    const target = next.network!.node(node)!;
    await expect(target.ensureOutbox()).rejects.toThrow("could not be cleared");
    expect(f.sent()).toEqual([]);
    expect(storage.kept.get(key)).toBe(raw);
    storage.blockOutbox();
    await target.ensureOutbox();
    f.check("pending");
    expect(unsent(next)).toEqual([]);
    await next.sendTo("s1", "new", [], false, node);
    expect(f.sent()).toEqual([`${node}:resume`]);
  },
);

removalTest(
  "removal while offline recovers only unsent text, even for an inactive Node",
  async (f) => {
    await f.remove();
    expect(f.storage.kept.has(f.key)).toBe(false);
    const client = await f.rejoin();
    expect(unsent(client)).toEqual([]);
    f.check("pending");
  },
);

for (const [name, fault] of [
  [
    "roster loss keeps the queued and persisting text once without releasing files or sends",
    "none",
  ],
  ["queued text survives a refused outbox overwrite", "records"],
  ["a short marker and a draft retain queued text once across a cold start", "marker"],
  ["a single failed checkpoint retains the queue until the next write succeeds", "index"],
  ["reconnect preserves the only copy of queued text across two failed index reads", "index-read"],
  ["queued text survives a failed marker read through readmission", "read"],
  ["queued text survives a failed draft write through readmission", "draft-readmission"],
  ["queued text survives a failed draft write through cold start", "draft"],
] as const)
  test(name, async () => {
    const a = machine(1, { s1: "One" });
    const machines = [a, machine(2, { other: "Elsewhere" })];
    const storage = slowStorage();
    const cluster = install(machines);
    let client = await openStored(cluster);
    try {
      const { networkId: network, nodeId: node, ownKey } = client.snapshot;
      const key = outboxStorageKey(ownKey, node);
      const queue = localSendsFor(client);
      const index = `removals:${ownKey}`;
      const savedAtDrop: boolean[] = [];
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
          onDropped: () => {
            const saved = fault === "marker" ? "native-drafts:removed" : index;
            savedAtDrop.push(!!storage.kept.get(saved)?.includes(text));
          },
          send: (entry) => client.sendTo("s1", text, [], false, node, undefined, entry.id),
        });
      }
      await toldOn();
      if (fault === "index") {
        storage.faults.write = (k) => {
          if (k !== index) return false;
          storage.faults.write = undefined;
          return true;
        };
      }
      if (fault === "records")
        storage.faults.write = (k, value) => k === key || (k === `removed:${key}` && value !== "1");
      if (fault === "marker") {
        storage.blockOutbox(key);
        storage.faults.write = (k, value) =>
          k === index || (k === `removed:${key}` && value !== "1");
      }
      if (fault === "read") storage.blockRead(`removed:${key}`);
      if (fault === "draft" || fault === "draft-readmission") storage.failDrafts(true);
      machines.shift();
      cluster.roster();
      if (fault === "index-read") client.suspend();
      storage.go();
      await beingStored(key);
      expect(savedAtDrop).toEqual([true, true]);
      if (fault === "read") expect(client.drafts.take(`${network}/new`)).toBe(undefined);
      if (fault === "index-read") {
        const checkpoint = storage.kept.get(index);
        expect(checkpoint).toContain("queued");
        expect(client.drafts.take(`${network}/new`)).toBeUndefined();
        let reads = 0;
        storage.faults.read = (k) => {
          if (k !== index) return;
          reads++;
          // The remaining Node opens its own outbox before the removal takes over.
          if (reads === 2 || reads === 3) throw new Error("Index read failed.");
        };
        await resumed({ client, cluster });
        await beingStored(key);
        expect(reads).toBe(3);
        expect(storage.kept.get(index)).toBe(checkpoint);
        expect(client.drafts.take(`${network}/new`)).toBeUndefined();
        storage.faults.read = undefined;
        await resumed({ client, cluster });
        await beingStored(key);
        expect(storage.kept.has(index)).toBe(false);
      } else if (fault === "marker") {
        expect(storage.kept.get(`removed:${key}`)).toBe("1");
        expect(storage.kept.has(index)).toBe(false);
        expect(Outbox.saved(storage.kept.get(key)!).map((row) => row.text)).toEqual(["persisting"]);
        expect(queue.forScope(network, node, "s1")).toEqual([]);
        const disk = new Map(storage.kept);
        await client.close();
        storage.faults.write = undefined;
        storage.blockOutbox();
        await clearOutboxStorage(ownKey, node);
        storage.kept.clear();
        for (const [k, value] of disk) storage.kept.set(k, value);
        machines.unshift(a);
        client = await openStored(cluster);
        await client.network!.node(node)!.ensureOutbox();
        expect(storage.kept.has(`removed:${key}`)).toBe(false);
        expect(unsent(client)).toEqual([]);
      } else if (fault === "draft") {
        const checkpoint = storage.kept.get(`removals:${client.snapshot.ownKey}`)!;
        expect(checkpoint).toContain("queued");
        expect(checkpoint).toContain("persisting");
        expect(checkpoint.includes("payload")).toBe(false);
        await client.close();
        storage.failDrafts(false);
        machines.unshift(a);
        client = await openStored(cluster);
      } else if (fault !== "none") {
        storage.faults.write = undefined;
        storage.blockRead();
        storage.failDrafts(false);
        machines.unshift(a);
        cluster.roster();
        await client.selectNode(node);
        await client.network!.node(node)!.ensureOutbox();
      }
      expect(client.drafts.take(`${network}/new`)?.value).toEqual([
        { text: "persisting\n\nqueued" },
      ]);
      expect(storage.kept.get("native-drafts:removed")).toContain("queued");
      expect(queue.forScope(network, node, "s1")).toEqual([]);
      expect(cluster.connections.flatMap(({ sent }) => sent)).toEqual([]);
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

test("a second wake during a pending write hands it to exactly one successor", async () => {
  const a = machine(1, { s1: "One" });
  const storage = slowStorage();
  const { client, cluster } = await paired([a]);
  try {
    const node = hex(a.key);
    const draft = `${client.snapshot.networkId}/new`;
    client.drafts.keep(draft, [{ text: "Still typing" }], new Map());
    storage.hold();
    const sending = outcome(client.sendTo("s1", "M0", [], false, node));
    await toldOn();
    const first = client.resume();
    await toldOn();
    client.suspend();
    const second = client.resume();
    await toldOn();
    expect(cluster.connections.length).toBe(2);
    expect(cluster.connections.flatMap(({ sent }) => sent)).toEqual([]);
    storage.go();
    await Promise.all([first, second]);
    cluster.connections[1]!.link();
    cluster.connections[1]!.tell();
    await toldOn();
    expect(await sending).toBe("sent");
    expect(unsent(client)).toEqual(["M0"]);
    expect(cluster.connections.map(({ sent }) => sent)).toEqual([[], [`${node}:resume`]]);
    expect(storage.early()).toBe(0);
    expect(client.drafts.take(draft)?.value[0]?.text).toBe("Still typing");
  } finally {
    storage.go();
    await client.close();
    storage.restore();
    cluster.restore();
  }
});

import { receipt } from "../a2ui/receipt.ts";
import { sendCardReply } from "../a2ui/send.ts";

test("removing a Node while a card waits preserves text once and never replays on readmission", async () => {
  const a = machine(1, { s1: "One" });
  const machines = [a, machine(2, { s1: "Other" })];
  const storage = slowStorage();
  const { client, cluster } = await paired(machines);
  try {
    client.open("s1");
    await toldOn();
    const { networkId: network, nodeId: node } = client.snapshot;
    const queue = localSendsFor(client);
    storage.hold();
    queue.enqueue({
      network,
      node,
      session: "s1",
      text: "first",
      files: [],
      parts: [{ text: "first" }],
      attachments: new Map(),
      steer: false,
      talk: false,
      send: (entry, owns) =>
        client.sendTo("s1", entry.text, [], false, node, undefined, entry.id, owns),
    });
    const sentId = receipt("call:release");
    const answer = outcome(
      sendCardReply(client, client.snapshot, "Selected: Deploy", sentId).then(() => {}),
    );
    await toldOn();
    machines.shift();
    cluster.roster();
    storage.go();
    await toldOn();
    await toldOn();
    machines.unshift(a);
    cluster.roster();
    await client.selectNode(node);
    await toldOn();
    expect(cluster.connections[0]!.sent).toEqual([]);
    expect(queue.forScope(network, node, "s1")).toEqual([]);
    expect(unsent(client)).toEqual([]);
    expect(
      client.drafts
        .take(`${network}/new`)
        ?.value.map((p) => p.text)
        .join(""),
    ).toBe("first\n\nSelected: Deploy");
    expect(await answer).toBe("refused");
  } finally {
    storage.go();
    await client.close();
    storage.restore();
    cluster.restore();
  }
});
