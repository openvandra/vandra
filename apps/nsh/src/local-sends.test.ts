import { KeptDevice } from "@openvandra/keywire/nodekit";
import { Uncertain } from "@openvandra/keywire/state";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client/client.ts";
import { hex } from "./client/outbox.ts";
import { install, machine } from "./client/resume-machines.ts";
import { toldOn } from "./client/told-mirror.ts";
import { storedDrafts } from "./draft-box.ts";
import { LocalSendQueue, localSendsFor, mergeDraftWithFiles } from "./local-sends.ts";

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 20));

test("LocalSendQueue drains same-session sends strictly in FIFO order while other sessions run freely", async () => {
  const q = new LocalSendQueue();
  const started: string[] = [];
  const resolvers = new Map<string, () => void>();

  q.enqueue({
    network: "n1",
    node: "nodeA",
    session: "s1",
    parts: [{ text: "First" }],
    text: "First",
    files: [],
    attachments: new Map(),
    steer: false,
    talk: false,
    send: (e) => {
      started.push(`${e.session}:${e.text}`);
      return new Promise<void>((r) => resolvers.set(e.text, r));
    },
  });

  q.enqueue({
    network: "n1",
    node: "nodeA",
    session: "s1",
    parts: [{ text: "Second" }],
    text: "Second",
    files: [],
    attachments: new Map(),
    steer: false,
    talk: false,
    send: (e) => {
      started.push(`${e.session}:${e.text}`);
      return new Promise<void>((r) => resolvers.set(e.text, r));
    },
  });

  q.enqueue({
    network: "n1",
    node: "nodeA",
    session: "s2",
    parts: [{ text: "Other" }],
    text: "Other",
    files: [],
    attachments: new Map(),
    steer: false,
    talk: false,
    send: (e) => {
      started.push(`${e.session}:${e.text}`);
      return Promise.resolve();
    },
  });

  await flush();
  // Second in s1 must wait for First; s2 runs immediately in parallel.
  expect(started).toEqual(["s1:First", "s2:Other"]);
  expect(q.forScope("n1", "nodeA", "s1").map((e) => e.text)).toEqual(["First", "Second"]);
  expect(q.forScope("n1", "nodeA", "s2")).toEqual([]);

  resolvers.get("First")?.();
  await flush();
  expect(started).toEqual(["s1:First", "s2:Other", "s1:Second"]);
  expect(q.forScope("n1", "nodeA", "s1").map((e) => e.text)).toEqual(["Second"]);

  resolvers.get("Second")?.();
  await flush();
  expect(q.forScope("n1", "nodeA", "s1")).toEqual([]);
});

test("LocalSendQueue marks failed sends retryable and Uncertain sends non-retryable", async () => {
  const q = new LocalSendQueue();
  let attempts = 0;

  const failEntry = q.enqueue({
    network: "n1",
    node: "nodeA",
    session: "s1",
    parts: [{ text: "Retryable" }],
    text: "Retryable",
    files: [],
    attachments: new Map(),
    steer: false,
    talk: false,
    send: async () => {
      attempts += 1;
      if (attempts === 1) throw new Error("offline");
    },
  });

  const uncEntry = q.enqueue({
    network: "n1",
    node: "nodeA",
    session: "s2",
    parts: [{ text: "Maybe" }],
    text: "Maybe",
    files: [],
    attachments: new Map(),
    steer: false,
    talk: false,
    send: async () => {
      throw new Uncertain(new Uint8Array(16), "unknown");
    },
  });

  await flush();
  expect(q.forScope("n1", "nodeA", "s1")[0]?.status).toBe("failed");
  expect(q.forScope("n1", "nodeA", "s2")[0]?.status).toBe("uncertain");
  // Uncertain must NEVER retry.
  expect(q.retry(uncEntry.id)).toBe(false);
  // Failed can retry and succeeds on attempt 2.
  expect(q.retry(failEntry.id)).toBe(true);
  await flush();
  expect(attempts).toBe(2);
  expect(q.forScope("n1", "nodeA", "s1")).toEqual([]);
});

test("mergeDraftWithFiles preserves both texts and remaps colliding attachment ids", () => {
  const f1 = new File(["aaa"], "a.txt", { type: "text/plain" });
  const f2 = new File(["bbb"], "b.txt", { type: "text/plain" });
  const merged = mergeDraftWithFiles(
    [{ text: "First" }, { attachment: { id: "file-1", name: "a.txt", mime: "text/plain" } }],
    new Map([["file-1", f1]]),
    [{ text: "Second" }, { attachment: { id: "file-1", name: "b.txt", mime: "text/plain" } }],
    new Map([["file-1", f2]]),
  );

  expect(merged.files.size).toBe(2);
  const attIds = merged.parts.flatMap((p) => (p.attachment ? [p.attachment.id] : []));
  expect(new Set(attIds).size).toBe(2);
  expect(merged.parts.filter((p) => p.text).map((p) => p.text)).toEqual([
    "First",
    "\n\n",
    "Second",
  ]);
});

for (const loss of ["forgotten", "revoked", "expired", "removed", "removed offline"] as const) {
  test(`${loss} access drops local messages, previews and waiting sends only for the affected scope`, async () => {
    const a = machine(1, { s: "One" });
    const b = machine(2, { s: "Other" });
    const roster = [a, b];
    const cluster = install(roster);
    const client = new NativeClient();
    const open = KeptDevice.open;
    let standing = (_state: { standing: string }) => {};
    Object.assign(KeptDevice, {
      open: async (...args: Parameters<typeof open>) =>
        Object.assign((await open(...args))!, {
          watch: (listener: typeof standing) => {
            standing = listener;
            return () => {};
          },
        }),
    });
    let release = () => {};
    try {
      const restoring = client.restore();
      while (!cluster.connections.length) await toldOn();
      cluster.connections[0].link();
      cluster.connections[0].tell();
      await restoring;
      const { networkId: network, nodeId: node } = client.snapshot;
      const key = `${network}/${node}/s`;
      const file = new File(["image"], "note.png");
      const attachments = new Map([["one", file]]);
      const parts = [{ text: "secret" }, { attachment: { id: "one", name: "note.png" } }];
      client.drafts.keep(key, parts, attachments);
      const queue = localSendsFor(client);
      const row = {
        network,
        node,
        session: "s",
        text: "secret",
        files: [file],
        attachments,
        parts,
        steer: false,
        talk: false,
      };
      const fail = async () => {
        throw new Error("Unavailable");
      };
      queue.enqueue({ ...row, send: async () => {} });
      queue.enqueue({ ...row, send: fail });
      queue.enqueue({ ...row, node: hex(b.key), send: fail });
      queue.enqueue({
        ...row,
        send: async () => {
          throw new Uncertain(new Uint8Array(16), "unknown");
        },
      });
      queue.enqueue({
        ...row,
        send: () =>
          new Promise<void>((resolve) => {
            release = resolve;
          }),
      });
      let sent = 0;
      queue.enqueue({
        ...row,
        send: async () => {
          sent++;
        },
      });
      await flush();
      expect(queue.recent(network, node, "s")).toHaveLength(1);
      expect(queue.forScope(network, node, "s")).toHaveLength(4);
      const partial = loss === "removed" || loss === "removed offline";
      if (partial) {
        roster.shift();
        if (loss === "removed") cluster.roster();
        else await client.resume();
      } else if (loss === "forgotten") await client.forget();
      else standing({ standing: loss });
      release();
      await flush();
      expect(sent).toBe(0);
      expect(queue.forScope(network, node, "s")).toEqual([]);
      expect(queue.recent(network, node, "s")).toEqual([]);
      expect(queue.forScope(network, hex(b.key), "s")).toHaveLength(partial ? 1 : 0);
      expect(client.drafts.take(key)).toBeUndefined();
    } finally {
      release();
      await client.close();
      cluster.restore();
    }
  });
}

test("only a real roster prunes a saved project draft, preserving other Nodes and the shared box", async () => {
  const a = machine(1, { s: "One" });
  const b = machine(2, { s: "Two" });
  const machines = [a, b];
  const cluster = install(machines);
  const open = KeptDevice.open;
  const network = hex(new Uint8Array(32).fill(95));
  const key = `${network}/${hex(b.key)}/new//repo`;
  const other = `${network}/${hex(a.key)}/s`;
  const shared = `${network}/new`;
  const account = "synthetic-roster";
  const saved = storedDrafts(account);
  for (const box of [key, other, shared]) saved.keep(box, [{ text: box }], new Map());
  await saved.flush();
  let loading = true;
  Object.assign(KeptDevice, {
    open: async (...args: Parameters<typeof open>) => {
      const device = (await open(...args))!;
      const owners = device.roster.owners.bind(device.roster);
      Object.assign(device.roster, { owners: () => (loading ? [] : owners()) });
      return device;
    },
  });
  const drafts = storedDrafts(account);
  const client = new NativeClient(undefined, drafts);
  try {
    await drafts.loaded;
    await client.restore();
    expect(drafts.take(key)?.value[0]?.text).toBe(key);
    loading = false;
    cluster.roster();
    expect(drafts.take(key)?.value[0]?.text).toBe(key);
    machines.pop();
    cluster.roster();
    await drafts.flush();
    const after = storedDrafts(account);
    await after.loaded;
    expect(after.take(other)?.value[0]?.text).toBe(other);
    expect(after.take(shared)?.value[0]?.text).toBe(shared);
    expect(after.take(key)).toBeUndefined();
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("readmission after revocation never restores an old outbox or dispatches its pending command", async () => {
  const node = machine(44, { s: "One" });
  const cluster = install([node]);
  const client = new NativeClient();
  const open = KeptDevice.open;
  let standing = (_state: { standing: string }) => {};
  Object.assign(KeptDevice, {
    open: async (...args: Parameters<typeof open>) =>
      Object.assign((await open(...args))!, {
        watch: (listener: typeof standing) => {
          standing = listener;
          return () => {};
        },
      }),
  });
  try {
    const restoring = client.restore();
    while (!cluster.connections.length) await toldOn();
    cluster.connections[0].link();
    cluster.connections[0].tell();
    await restoring;
    const key = hex(node.key);
    Object.assign(client.network!.node(key)!.remote, {
      resume: () => new Promise(() => {}),
    });
    await client.sendTo("s", "private pending", [], false, key);
    expect(client.snapshot.unsent.map((row) => row.text)).toEqual(["private pending"]);
    standing({ standing: "revoked" });
    expect(client.snapshot.phase).toBe("unpaired");
    await client.restore();
    const back = cluster.connections.at(-1)!;
    back.link();
    back.tell();
    await toldOn();
    expect(back.sent).toEqual([]);
    expect(client.snapshot.unsent).toEqual([]);
  } finally {
    await client.close();
    cluster.restore();
  }
});
