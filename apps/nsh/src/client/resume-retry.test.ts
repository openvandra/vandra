import { KeptDevice, memoryDeviceStore, type StoredDevice } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { Storage } from "nsh";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { identityDeviceStore } from "./identity-store.ts";
import { pairingTarget } from "./invite.ts";
import type { TerminalChannel } from "./node-store.ts";
import { reconnectEndpoint } from "./reconnect.ts";
import { install, machine, paired, titles } from "./resume-machines.ts";
import { toldOn } from "./told-mirror.ts";

function gate() {
  let release = () => {};
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  return { wait, release };
}

// Leave short UI timers alone. Run deadlines and backoff only when asked.
function clock() {
  const set = globalThis.setTimeout;
  const clear = globalThis.clearTimeout;
  const timers = new Map<ReturnType<typeof set>, { ms: number; run: () => void }>();
  globalThis.setTimeout = ((run: () => void, ms = 0) => {
    if (ms < 500) return set(run, ms);
    const id = set(run, 60_000);
    timers.set(id, { ms, run });
    return id;
  }) as typeof set;
  globalThis.clearTimeout = ((id: Parameters<typeof clear>[0]) => {
    if (id !== undefined) timers.delete(id);
    clear(id);
  }) as typeof clear;
  return {
    async fire(ms: number) {
      const hit = [...timers].reverse().find(([, timer]) => timer.ms === ms);
      if (!hit) throw new Error(`No timer for ${ms} ms`);
      clearTimeout(hit[0]);
      hit[1].run();
      await toldOn();
    },
    pending: (ms: number) => [...timers.values()].filter((t) => t.ms === ms).length,
    restore() {
      for (const id of timers.keys()) clear(id);
      globalThis.setTimeout = set;
      globalThis.clearTimeout = clear;
    },
  };
}

const fixture = () => paired([machine(1, { s: "One" })]);

test("a stuck close cannot block recovery or reset readiness later", async () => {
  const { client, cluster } = await fixture();
  const time = clock();
  const old = gate();
  try {
    const network = client.network!;
    network.state.close = () => old.wait;
    const resuming = client.resume();
    await toldOn();
    expect(network.closed).toBe(true);
    expect(client.snapshot.connected).toBe(false);
    await time.fire(4000);
    expect(cluster.connections.length).toBe(2);
    cluster.connections[1]!.link();
    cluster.connections[1]!.tell();
    await resuming;
    old.release();
    await toldOn();
    expect(client.snapshot.sessionsReady).toBe(true);
    expect(client.snapshot.connected).toBe(true);
  } finally {
    old.release();
    await client.close();
    cluster.restore();
    time.restore();
  }
});

for (const step of ["load", "device", "state"]) {
  test(`recovery times out at ${step}, retries and discards the late result`, async () => {
    const { client, cluster } = await fixture();
    const time = clock();
    const old = gate();
    let disposed = 0;
    const open = State.open;
    const kept = KeptDevice.open;
    const load = client.store.load;
    try {
      if (step === "load") {
        client.store.load = async () => {
          client.store.load = load;
          await old.wait;
          return { device: {} as StoredDevice, records: [] };
        };
      } else if (step === "device") {
        KeptDevice.open = async () => {
          KeptDevice.open = kept;
          await old.wait;
          return undefined;
        };
      } else if (step === "state") {
        State.open = async (...args) => {
          State.open = open;
          const state = await open(...args);
          state.close = async () => {
            disposed++;
          };
          await old.wait;
          return state;
        };
      }
      const resuming = client.resume();
      await toldOn();
      await time.fire(10_000);
      expect(time.pending(500)).toBe(1);
      await time.fire(500);
      const fresh = client.network;
      expect(Boolean(fresh)).toBe(true);
      cluster.connections.at(-1)!.link();
      cluster.connections.at(-1)!.tell();
      old.release();
      await resuming;
      await toldOn();
      expect(client.network).toBe(fresh);
      expect(client.snapshot.connected).toBe(true);
      expect(client.snapshot.error).toBe("");
      expect(client.settled).toBe(true);
      if (step === "state") expect(disposed).toBe(1);
    } finally {
      old.release();
      await client.close();
      time.restore();
      cluster.restore();
    }
  });
}

test("startup retries a locked store and stops on explicit absence", async () => {
  const cluster = install([machine(1, { s: "One" })]);
  const store = memoryDeviceStore();
  const client = new NativeClient(store);
  const time = clock();
  let attempts = 0;
  let clears = 0;
  store.load = async () => {
    if (++attempts === 1) throw new Error("Locked");
    return undefined;
  };
  store.clear = async () => {
    clears++;
  };
  try {
    await client.restore();
    expect(client.snapshot.error).toContain("Locked");
    await time.fire(500);
    expect(client.snapshot.phase).toBe("paired");
    KeptDevice.open = async () => undefined;
    await client.resume();
    expect(client.snapshot.phase).toBe("unpaired");
    expect(time.pending(500)).toBe(0);
    expect(clears).toBe(0);
  } finally {
    await client.close();
    time.restore();
    cluster.restore();
  }
});

test("a stalled read permits later reads, but writes still exclude reads", async () => {
  const old = gate();
  const writing = gate();
  let loads = 0;
  const store = identityDeviceStore({
    load: async () => {
      if (++loads === 1) await old.wait;
      return null;
    },
    save: async () => {},
    delete: () => writing.wait,
  });
  const read = store.load();
  try {
    expect(await store.load()).toBe(undefined);
    const clear = store.clear();
    await expect(store.load()).rejects.toThrow();
    writing.release();
    await clear;
    old.release();
    await expect(read).rejects.toThrow();
  } finally {
    old.release();
    writing.release();
    await read.catch(() => {});
  }
});

test("failures back off, keep rows and drafts, and stop on close", async () => {
  const { client, cluster } = await fixture();
  const time = clock();
  const draft = `${client.snapshot.networkId}/new`;
  client.drafts.keep(draft, [{ text: "kept" }], new Map());
  try {
    cluster.fail("open");
    await client.resume();
    for (const delay of [500, 1000, 2000, 4000, 8000, 16000, 30000, 30000]) {
      expect(titles(client.snapshot.sessions)).toEqual({ s: "One" });
      expect(client.snapshot.phase).toBe("paired");
      await time.fire(delay);
    }
    cluster.fail(undefined);
    await client.resume();
    expect(time.pending(30000)).toBe(0);
    expect(client.drafts.take(draft)?.value[0]?.text).toBe("kept");
    cluster.fail("roster");
    await client.resume();
    expect(time.pending(500)).toBe(1);
    await client.close();
    expect(time.pending(500)).toBe(0);
  } finally {
    await client.close();
    cluster.restore();
    time.restore();
  }
});

test("foreground replaces a blocked read and ignores late absence", async () => {
  const { client, cluster } = await fixture();
  const old = gate();
  const load = client.store.load;
  client.store.load = async () => {
    client.store.load = load;
    await old.wait;
    return { device: {} as StoredDevice, records: [] };
  };
  try {
    const first = client.resume();
    await toldOn();
    await client.resume();
    expect(cluster.connections.length).toBe(2);
    cluster.connections[1]!.link();
    cluster.connections[1]!.tell();
    old.release();
    await first;
    await toldOn();
    expect(client.snapshot.connected).toBe(true);
    expect(client.snapshot.phase).toBe("paired");
    expect(client.resumed()).toBe(undefined);
  } finally {
    old.release();
    await client.close();
    cluster.restore();
  }
});

test("background during recovery stops work until foreground and skips backoff", async () => {
  const { client, cluster } = await fixture();
  const time = clock();
  const go = cluster.hold();
  const sleep = () => (client as NativeClient & { suspend?: () => void }).suspend?.();
  try {
    const first = client.resume();
    await toldOn();
    sleep();
    go();
    await first;
    expect(cluster.connections.length).toBe(1);
    cluster.fail("open");
    await client.resume();
    expect(time.pending(500)).toBe(1);
    sleep();
    expect(time.pending(500)).toBe(0);
    cluster.fail(undefined);
    await client.resume();
    expect(cluster.connections.length).toBe(2);
    sleep();
    expect(client.network).toBe(undefined);
  } finally {
    go();
    await client.close();
    cluster.restore();
    time.restore();
  }
});

test("an overdue remote without a watch event cannot stay connected on screen", async () => {
  const { client, cluster } = await fixture();
  try {
    const node = client.network!.activeNode()!;
    Object.defineProperty(node.remote, "state", { get: () => "waiting" });
    expect(client.snapshot.connected).toBe(true);
    (client as NativeClient & { checkConnection?: () => void }).checkConnection?.();
    await toldOn();
    expect(client.snapshot.connected).toBe(false);
    expect(cluster.connections.length).toBe(2);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("an endpoint ignoring cancellation cannot stop its retry loop", async () => {
  const time = clock();
  const old = gate();
  const calls: AbortSignal[] = [];
  const stop = reconnectEndpoint(
    {
      connect: async (_url, _key, signal) => {
        calls.push(signal!);
        await old.wait;
      },
    },
    {
      state: "waiting",
      watch(fn) {
        fn("waiting");
        return () => {};
      },
    },
    "ws://127.0.0.1/ws",
    new Uint8Array(32),
  );
  try {
    await time.fire(500);
    await time.fire(10_000);
    expect(calls[0]!.aborted).toBe(true);
    await time.fire(1000);
    expect(calls.length).toBe(2);
    stop();
    expect(calls[1]!.aborted).toBe(true);
  } finally {
    old.release();
    stop();
    time.restore();
  }
});

test("a whole network stuck waiting is reopened after normal retries have had time", async () => {
  const { client, cluster } = await fixture();
  const now = Date.now;
  const check = () =>
    (client as NativeClient & { checkConnection?: () => void }).checkConnection?.();
  try {
    await client.resume();
    check();
    const since = Date.now();
    Date.now = () => since + 20_000;
    check();
    expect(cluster.connections.length).toBe(2);
    Date.now = () => since + 55_000;
    check();
    await toldOn();
    expect(cluster.connections.length).toBe(3);
    cluster.connections[2]!.link();
    cluster.connections[2]!.tell();
    await toldOn();
    expect(client.snapshot.connected).toBe(true);
  } finally {
    Date.now = now;
    await client.close();
    cluster.restore();
  }
});

function wake(client: NativeClient) {
  const check: (immediate: boolean) => void = client.checkConnection.bind(client);
  check(true);
}

test("a responsive sibling keeps its terminal while only the offline Node redials", async () => {
  const { client, cluster } = await paired([machine(1, {}), machine(2, {}), machine(3, {})]);
  const slow = gate();
  const checked: number[] = [];
  const dialed: number[] = [];
  let ends = 0;
  try {
    const network = client.network!;
    const [active, other] = [...network.nodes.values()];
    other!.terminalChannels.add({ end: () => ends++ } as unknown as TerminalChannel);
    Object.defineProperty(active!.remote, "state", { get: () => "waiting" });
    Object.assign(network.transport, {
      syncRoster: async (key: Uint8Array) => {
        checked.push(key[0]!);
        if (key[0] === 2) await slow.wait;
      },
      ready: async (key: Uint8Array) => dialed.push(key[0]!),
    });
    wake(client);
    wake(client);
    expect(client.resumed()).toBeUndefined();
    await toldOn();
    expect(cluster.connections.length).toBe(1);
    expect(ends).toBe(0);
    expect(checked.sort()).toEqual([2, 3]);
    expect(dialed).toEqual([1]);
    expect(client.snapshot.connected).toBe(false);
    expect(client.settled).toBe(true);
  } finally {
    slow.release();
    await client.close();
    cluster.restore();
  }
});

test("a connected but silent transport gets one bounded check before replacement", async () => {
  const { client, cluster } = await fixture();
  const time = clock();
  const slow = gate();
  let probes = 0;
  try {
    Object.assign(client.network!.transport, {
      syncRoster: () => {
        probes++;
        return slow.wait;
      },
    });
    wake(client);
    wake(client);
    expect(client.settled).toBe(true);
    expect(client.snapshot.connected).toBe(true);
    expect(probes).toBe(1);
    await time.fire(3000);
    expect(cluster.connections.length).toBe(2);
    slow.release();
    await toldOn();
    expect(cluster.connections.length).toBe(2);
  } finally {
    slow.release();
    await client.close();
    cluster.restore();
    time.restore();
  }
});

test("a backwards wall clock restarts the offline grace period", async () => {
  const { client, cluster } = await fixture();
  const now = Date.now;
  try {
    await client.resume();
    client.checkConnection();
    const back = now() - 3600_000;
    Date.now = () => back;
    client.checkConnection();
    Date.now = () => back + 51_000;
    client.checkConnection();
    await toldOn();
    expect(cluster.connections.length).toBe(3);
  } finally {
    Date.now = now;
    await client.close();
    cluster.restore();
  }
});

test("a synchronous peer watcher that suspends startup cannot publish or leak", async () => {
  const cluster = install([machine(1, {})]);
  const client = new NativeClient();
  let disposed = 0;
  try {
    Object.assign(cluster.device, {
      client: () => ({
        watch: () => {
          client.suspend();
          return () => disposed++;
        },
        close() {},
      }),
    });
    await client.restore();
    expect(client.network).toBeUndefined();
    expect(client.snapshot.phase).toBe("restoring");
    expect(disposed).toBe(1);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("a manual pairing cancels an in-flight retry before its late result", async () => {
  const cluster = install([machine(1, {})]);
  const store = memoryDeviceStore();
  const client = new NativeClient(store);
  const time = clock();
  const old = gate();
  let reads = 0;
  try {
    store.load = async () => {
      if (++reads === 1) throw new Error("Locked");
      await old.wait;
      return undefined;
    };
    await client.restore();
    await time.fire(500);
    expect(reads).toBe(2);
    await expect(client.pair("vandra:invalid")).rejects.toThrow();
    old.release();
    await toldOn();
    expect(cluster.connections.length).toBe(0);
    expect(client.snapshot.phase).toBe("unpaired");
  } finally {
    old.release();
    await client.close();
    cluster.restore();
    time.restore();
  }
});

test("slow outbox reads retry independently while the saved address connects", async () => {
  const { getItem, setItem } = Storage;
  let saved: string | null = null;
  const { client, cluster } = await fixture();
  const slow = gate();
  const second = gate();
  const time = clock();
  let dials = 0;
  let reads = 0;
  try {
    Object.assign(Storage, {
      setItem: async (key: string, value: string) => {
        if (key.startsWith("outbox:") && !saved) saved = value;
      },
      getItem: async (key: string) => {
        if (!key.startsWith("outbox:")) return null;
        await (++reads === 1 ? slow.wait : second.wait);
        return saved;
      },
    });
    await client.sendTo("s", "queued", [], false, client.snapshot.nodeId);
    await toldOn();
    expect(saved).toContain("pending");
    Object.assign(cluster.device, {
      url: "ws://127.0.0.1/ws",
      client: () => ({
        watch: () => () => {},
        connect: async () => {
          dials++;
          cluster.connections[1]!.link();
          cluster.connections[1]!.tell();
        },
        close() {},
      }),
    });
    const resuming = client.resume();
    await toldOn();
    expect(reads).toBe(1);
    await time.fire(500);
    expect(dials).toBe(1);
    expect(client.snapshot.connected).toBe(true);
    expect(client.settled).toBe(true);
    await time.fire(10_000);
    expect(client.snapshot.connected).toBe(true);
    await time.fire(500);
    expect(reads).toBe(2);
    slow.release();
    await toldOn();
    expect(cluster.connections[1]!.sent).toEqual([]);
    second.release();
    await resuming;
    await toldOn();
    expect(cluster.connections.length).toBe(2);
    expect(cluster.connections[1]!.sent).toEqual([`${client.snapshot.nodeId}:resume`]);
    expect(client.snapshot.error).toBe("");
  } finally {
    second.release();
    slow.release();
    Object.assign(Storage, { getItem, setItem });
    await client.close();
    cluster.restore();
    time.restore();
  }
});

test("a check during the first owned attachment cannot replace it", async () => {
  const cluster = install([machine(1, {})]);
  const client = new NativeClient();
  const of = KeptDevice.of;
  const prefix = [
    0x30, 0x2e, 0x02, 0x01, 0, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x04, 0x22, 0x04, 0x20,
  ];
  const owned = JSON.stringify({
    pkcs8: btoa(String.fromCharCode(...prefix, ...new Uint8Array(32).fill(1))),
    public: "02".repeat(32),
    network: "03".repeat(32),
    node: "01".repeat(32),
    url: "http://127.0.0.1:17879/",
    records: ["AQID"],
  });
  try {
    Object.assign(KeptDevice, { of: async () => cluster.device });
    const stop = client.watch((snapshot) => {
      if (snapshot.phase !== "paired") return;
      stop();
      const remote = client.network!.activeNode()!.remote;
      Object.defineProperty(remote, "state", { get: () => "connected" });
      wake(client);
    });
    await client.connectOwned(owned);
    await toldOn();
    expect(client.settled).toBe(true);
    expect(cluster.connections.length).toBe(1);
  } finally {
    KeptDevice.of = of;
    await client.close();
    cluster.restore();
  }
});

function silentNode(silent: number) {
  const machines = [machine(1, { a: "First" }), machine(2, { b: "Second" })];
  machines[1]!.said.push("back");
  const cluster = install(machines);
  const client = new NativeClient(memoryDeviceStore());
  const time = clock();
  const stuck = gate();
  const retired: number[] = [];
  const dialed: number[] = [];
  const replies: number[] = [];
  const old = gate();
  const closed = gate();
  let replace = () => {};
  let pending: AbortSignal | undefined;
  const makeClient = cluster.device.client;
  Object.assign(cluster.device, {
    client: ({ dialers }: { dialers: { track?: (path: unknown) => void } }) => {
      for (const { key } of machines) {
        const id = key[0]!;
        const path = {
          peer: key,
          closed: id === silent ? old.wait : closed.wait,
          goAway: () => retired.push(id),
        };
        dialers.track?.(path);
        if (id === silent) {
          replace = () => {
            old.release();
            dialers.track?.({ ...path, closed: closed.wait });
          };
        }
      }
      return {
        ...makeClient(),
        // Draining paths still look connected to existing subscribers.
        peers: () =>
          machines
            .filter(({ key }) => !retired.includes(key[0]!) || dialed.includes(key[0]!))
            .map(({ key }) => ({ key, path: "direct", since: 1 })),
        syncRoster: async (key: Uint8Array, signal: AbortSignal) => {
          if (key[0] === silent && !dialed.length) {
            pending = signal;
            return stuck.wait;
          }
          replies.push(key[0]!);
        },
        ready: async (key: Uint8Array) => {
          // A cached path would satisfy ready without actually redialing.
          if (!retired.includes(key[0]!)) return;
          dialed.push(key[0]!);
          replace();
          cluster.connections[0]!.tell();
        },
      };
    },
  });
  return {
    client,
    cluster,
    time,
    retired,
    dialed,
    replies,
    replace: () => replace(),
    pending: () => pending,
    release: stuck.release,
    async close() {
      old.release();
      closed.release();
      stuck.release();
      await client.close();
      time.restore();
      cluster.restore();
    },
  };
}

test("a sibling reply cannot mask a silent selected Node or cancel its deadline", async () => {
  const testNode = silentNode(1);
  const { client, cluster, time, replies, retired, dialed, pending } = testNode;
  let ended = 0;
  try {
    await client.restore();
    cluster.connections[0]!.link();
    cluster.connections[0]!.tell();
    const network = client.network!;
    const sibling = [...network.nodes.values()][1]!;
    sibling.terminalChannels.add({ end: () => ended++ } as unknown as TerminalChannel);
    client.checkConnection(true);
    await toldOn();
    expect(replies).toEqual([2]);
    expect(pending()?.aborted).toBe(false);
    expect(time.pending(3000)).toBe(1);
    await time.fire(3000);
    expect(pending()?.aborted).toBe(true);
    expect(retired).toEqual([1]);
    expect(dialed).toEqual([1]);
    client.checkConnection(true);
    await toldOn();
    testNode.release();
    await toldOn();
    expect(replies).toEqual([2, 1, 2]);
    expect(dialed).toEqual([1]);
    expect(client.network).toBe(network);
    expect(cluster.connections.length).toBe(1);
    expect(sibling.connection.connected).toBe(true);
    expect(ended).toBe(0);
  } finally {
    await testNode.close();
  }
});

for (const when of ["before", "after"]) {
  test(`switching to B ${when} its timeout restores B and keeps A's terminal usable`, async () => {
    const testNode = silentNode(2);
    const { client, cluster, time, replies, retired, dialed } = testNode;
    let ended = 0;
    let sent = 0;
    try {
      await client.restore();
      cluster.connections[0]!.link();
      const network = client.network!;
      const a = network.activeNode()!;
      const b = [...network.nodes.values()][1]!;
      Object.assign(a.remote, {
        openChannel: async () => ({
          abandon: () => ended++,
          async send() {
            if (ended) throw new Error("Terminal ended");
            sent++;
          },
        }),
      });
      client.open("a");
      const terminal = await client.workspaceTerminal("a", "shell", false);
      client.checkConnection(true);
      await toldOn();
      expect(replies).toEqual([1]);
      if (when === "before") {
        await client.selectNode(b.key, "b");
        await toldOn();
      }
      expect(retired).toEqual([]);
      expect(dialed).toEqual([]);
      await time.fire(3000);
      expect(retired).toEqual([2]);
      expect(testNode.pending()?.aborted).toBe(true);
      if (when === "after") {
        expect(dialed).toEqual([]);
        expect(b.remote.state).toBe("connected");
        await client.selectNode(b.key, "b");
      }
      await toldOn();
      expect(dialed).toEqual([2]);
      expect(client.snapshot.items.map((item) => item.id)).toEqual(["back"]);
      testNode.release();
      client.checkConnection();
      await toldOn();
      expect(replies).toEqual([1]);
      expect(dialed).toEqual([2]);
      expect(client.network).toBe(network);
      expect(cluster.connections.length).toBe(1);
      expect(ended).toBe(0);
      await terminal.send({ case: "data", value: new Uint8Array([1]) });
      expect(sent).toBe(1);
      terminal.end();
      expect(ended).toBe(1);
    } finally {
      await testNode.close();
    }
  });
}

test("a Node coming online during a check does not mask a silent selected Node", async () => {
  const testNode = silentNode(2);
  const { client, cluster, time, retired, dialed, replies } = testNode;
  try {
    await client.restore();
    const network = client.network!;
    const a = network.activeNode()!;
    const b = [...network.nodes.values()][1]!;
    Object.defineProperty(b.remote, "state", { get: () => "connected" });
    expect(a.remote.state).toBe("waiting");
    client.checkConnection(true);
    await toldOn();
    expect(testNode.pending()?.aborted).toBe(false);
    expect(replies).toEqual([]);
    cluster.connections[0]!.link();
    await client.selectNode(b.key, "b");
    await toldOn();
    expect(a.remote.state).toBe("connected");
    await time.fire(3000);
    await toldOn();
    expect(retired).toEqual([2]);
    expect(dialed).toEqual([2]);
    expect(client.snapshot.items.map((item) => item.id)).toEqual(["back"]);
    expect(client.network).toBe(network);
    expect(cluster.connections.length).toBe(1);
    expect(a.connection.connected).toBe(true);
  } finally {
    await testNode.close();
  }
});

test("a path replaced during a silent probe survives its old deadline", async () => {
  const testNode = silentNode(1);
  const { client, cluster, time, retired, dialed } = testNode;
  try {
    await client.restore();
    cluster.connections[0]!.link();
    client.checkConnection(true);
    await toldOn();
    // Even the timestamp can match if both dials land in one millisecond.
    testNode.replace();
    await toldOn();
    await time.fire(3000);
    expect(retired).toEqual([]);
    expect(dialed).toEqual([]);
    expect(cluster.connections.length).toBe(1);
  } finally {
    await testNode.close();
  }
});

for (const outcome of ["failure", "success"]) {
  test(`foreground during deletion allows recovery or immediate pairing after ${outcome}`, async () => {
    const { client, cluster } = await fixture();
    const clearing = gate();
    const started = gate();
    const of = KeptDevice.of;
    try {
      client.store.clear = async () => {
        started.release();
        await clearing.wait;
        if (outcome === "failure") throw new Error("Could not delete");
      };
      const forgetting = client.forget();
      await started.wait;
      client.suspend();
      client.checkConnection(true);
      expect(client.network).toBeUndefined();
      expect(cluster.connections.length).toBe(1);
      clearing.release();
      if (outcome === "failure") {
        await expect(forgetting).rejects.toThrow("Could not delete");
        await toldOn();
      } else {
        await forgetting;
        expect(client.snapshot.phase).toBe("unpaired");
        // A newly admitted identity goes through the normal pairing attachment.
        const invite =
          "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/invites/fausukzmfuxc6mbrgiztinjwg4#key=mrswmz3infvgw3dnnzxxa4lson2hk5txpb4xu634pv7h7aebqkbq&secret=zde4vs6mzxhm7ugr2lj5jvow27mntww33to55x7a4hrohzhf43tq&at=https%3A%2F%2Fnode.example.test";
        const { network, node } = pairingTarget(invite);
        client.store.load = async () => ({
          device: { network, node } as StoredDevice,
          records: [new Uint8Array([1])],
        });
        Object.assign(KeptDevice, { of: async () => cluster.device });
        await client.pair(invite);
      }
      expect(cluster.connections.length).toBe(2);
      cluster.connections[1]!.link();
      cluster.connections[1]!.tell();
      await toldOn();
      expect(client.settled).toBe(true);
      expect(client.snapshot.connected).toBe(true);
    } finally {
      clearing.release();
      KeptDevice.of = of;
      await client.close();
      cluster.restore();
    }
  });
}

test("a draining path cannot suppress saved address retries", async () => {
  const time = clock();
  const key = new Uint8Array(32).fill(1);
  let calls = 0;
  const transport = {
    connect: async () => {
      if (++calls === 1) throw new Error("Address unavailable");
    },
    peers: () => (calls < 2 ? [] : [{ key, path: "direct" as const, since: 0, rtt: 1 }]),
  };
  const stop = reconnectEndpoint(
    transport,
    {
      state: "connected",
      watch(fn) {
        fn("connected");
        return () => {};
      },
    },
    "ws://127.0.0.1/ws",
    key,
  );
  try {
    stop.retry();
    await toldOn();
    expect(calls).toBe(1);
    await time.fire(1000);
    expect(calls).toBe(2);
    expect(time.pending(500)).toBe(0);
  } finally {
    stop();
    time.restore();
  }
});
