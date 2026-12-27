import { Storage } from "nsh";
import { expect, test } from "nsh/test";
import { storedDrafts } from "../draft-box.ts";
import { localSendsFor } from "../local-sends.ts";
import { NativeClient } from "./client.ts";
import { clearOutboxStorage, outboxStorageKey } from "./node-store.ts";
import { hex, Outbox } from "./outbox.ts";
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
  const faults: { read?: (key: string) => void; write?: (key: string, value: string) => boolean } =
    {};
  let blocked: string | undefined;
  let unreadable: string | undefined;
  Object.assign(Storage, {
    getItem: async (key: string) => {
      faults.read?.(key);
      if (key === unreadable) throw new Error("Outbox read failed.");
      if (writing.has(key)) early++;
      return kept.get(key) ?? null;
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
    async rejoin() {
      cluster.roster();
      await client.selectNode(node);
      await client.network!.node(node)!.ensureOutbox();
      return client;
    },
    async restart(blockErase = false) {
      await client.close();
      // Restore just the disk image, without an in-process removal.
      const disk = new Map(storage.kept);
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
  storage.faults.write = undefined;
  storage.blockOutbox();
  await f.rejoin();
  f.check("pending");
  expect(storage.kept.get("native-drafts:removed")).toContain("pending");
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
  expect(f.sent()).toEqual([]);
  expect(f.draft()).toEqual([{ text: "pending" }]);
  expect(unsent(next)).toEqual(["accepted"]);
  expect(Outbox.saved(storage.kept.get(key)!).map((m) => m.text)).toEqual(["accepted"]);
});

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
  storage.blockOutbox(key);
  await clearOutboxStorage(f.ownKey, f.node);
  storage.blockOutbox();
  storage.blockRead(marker);
  await f.remove();
  expect(f.draft()).toBe(undefined);
  expect(storage.kept.get(marker)).toBe("discard");
  expect(storage.kept.get(key)).toBe(f.raw);
  storage.blockRead();
  await f.restart();
  f.check();
});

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
  ["queued text survives when only the short removal marker and drafts are writable", "records"],
  ["queued text survives a failed marker read through readmission", "read"],
  ["queued text survives a failed draft write through readmission", "draft"],
] as const)
  test(name, async () => {
    const a = machine(1, { s1: "One" });
    const machines = [a, machine(2, { other: "Elsewhere" })];
    const storage = slowStorage();
    const cluster = install(machines);
    const client = await openStored(cluster);
    try {
      const { networkId: network, nodeId: node } = client.snapshot;
      const key = outboxStorageKey(client.snapshot.ownKey, node);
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
      if (fault === "records")
        storage.faults.write = (k, value) => k === key || (k === `removed:${key}` && value !== "1");
      if (fault === "read") storage.blockRead(`removed:${key}`);
      if (fault === "draft") storage.failDrafts(true);
      machines.shift();
      cluster.roster();
      storage.go();
      await beingStored(key);
      if (fault === "read") expect(client.drafts.take(`${network}/new`)).toBe(undefined);
      if (fault !== "none") {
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
