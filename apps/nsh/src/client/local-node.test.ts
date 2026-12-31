import { type DeviceStore, KeptDevice, type StoredDevice } from "@openvandra/keywire/nodekit";
import { expect, test } from "nsh/test";
import { parseAppKey } from "./app-key.ts";
import { installFakeClock } from "./blackhole-remote.ts";
import { NativeClient } from "./client.ts";
import {
  dedupeNearbyWithLocal,
  LocalNodeMonitor,
  localNeedsPassword,
  localNodeTarget,
  onboardingMode,
  parseLoopbackAddress,
  probeLocalNode,
  shouldConfirmNewNetwork,
} from "./local-node.ts";
import { generateIdentity } from "./pair.ts";
import { PasswordRequired } from "./pair-address.ts";
import { STORE_TIMEOUT_MS } from "./timeout.ts";

const VALID_BODY = JSON.stringify({
  vandra: "node",
  node: {
    network: "ab".repeat(32),
    key: "cd".repeat(32),
    name: "Studio Mac",
    networkName: "Home Network",
    password: false,
  },
});

const PKCS8_PREFIX = [
  0x30, 0x2e, 0x02, 0x01, 0, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x04, 0x22, 0x04, 0x20,
];
const SYNTHETIC_APP_KEY = JSON.stringify({
  pkcs8: btoa(String.fromCharCode(...PKCS8_PREFIX, ...new Uint8Array(32).fill(7))),
  public: "08".repeat(32),
  network: "09".repeat(32),
  node: "0a".repeat(32),
  url: "http://127.0.0.1:17979/",
  records: ["AQID"],
});

test("discovers a running local Vandra Node over loopback HTTP /vandra", async () => {
  const seenUrls: string[] = [];
  const node = await probeLocalNode({
    fetch: async (input) => {
      seenUrls.push(String(input));
      return new Response(VALID_BODY, {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    },
  });
  expect(seenUrls).toEqual(["http://127.0.0.1:7878/vandra"]);
  expect(node).toEqual({
    network: "ab".repeat(32),
    key: "cd".repeat(32),
    name: "Studio Mac",
    networkName: "Home Network",
    address: "127.0.0.1:7878",
    password: false,
  });
  if (typeof node === "string") throw new Error("Unexpected inconclusive result");
  expect(onboardingMode({ hasHelper: true, hasOwnNetwork: false, localNode: node })).toEqual({
    kind: "local-node",
    node,
  });
});

test("returns undefined when no local Node answers and keeps fresh onboarding", async () => {
  const node = await probeLocalNode({
    fetch: async () => {
      throw new TypeError("connection refused");
    },
  });
  expect(node).toBeUndefined();
  if (typeof node === "string") throw new Error("Unexpected inconclusive result");
  expect(onboardingMode({ hasHelper: true, hasOwnNetwork: false, localNode: node })).toEqual({
    kind: "fresh",
  });
});

test("times out promptly when the loopback port stalls without blocking", async () => {
  let aborted = false;
  const started = Date.now();
  const node = await probeLocalNode({
    timeoutMs: 60,
    fetch: async (_input, init) =>
      await new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener("abort", () => {
          aborted = true;
          reject(new Error("aborted"));
        });
      }),
  });
  const elapsed = Date.now() - started;
  expect(node).toBe("timeout");
  expect(aborted).toBe(true);
  expect(elapsed < 1000).toBe(true);
});

test("treats another program occupying port 7878 or returning fake payloads as not found", async () => {
  const bogusResponses = [
    new Response("<html><body>Other App</body></html>", { status: 200 }),
    new Response(JSON.stringify({ status: "ok" }), { status: 200 }),
    new Response(
      JSON.stringify({
        vandra: "relay",
        node: { network: "ab".repeat(32), key: "cd".repeat(32), name: "Impostor" },
      }),
      { status: 200 },
    ),
    new Response(
      JSON.stringify({
        vandra: "node",
        node: { network: "not-hex", key: "cd".repeat(32), name: "Bad Key" },
      }),
      { status: 200 },
    ),
    new Response(
      JSON.stringify({
        vandra: "node",
        node: { network: "ab".repeat(32), key: "cd".repeat(32), name: "   \n\t " },
      }),
      { status: 200 },
    ),
    new Response("x".repeat(65537), { status: 200 }),
    new Response(VALID_BODY, { status: 500 }),
    new Response("", { status: 404 }),
  ];

  for (const response of bogusResponses) {
    const found = await probeLocalNode({ fetch: async () => response });
    expect(found).toBeUndefined();
  }

  // Non-loopback addresses are rejected before any request is attempted.
  let fetched = false;
  for (const bad of ["192.0.2.5:7878", "localhost:7878", "127.0.0.1:0", "127.0.0.1:70000"]) {
    expect(parseLoopbackAddress(bad)).toBeUndefined();
    const found = await probeLocalNode({
      address: bad,
      fetch: async () => {
        fetched = true;
        return new Response(VALID_BODY);
      },
    });
    expect(found).toBeUndefined();
  }
  expect(fetched).toBe(false);
});

test("local discovery never skips pairing or grants trust on spoofed /vandra payloads", () => {
  const spoofed = {
    network: "ab".repeat(32),
    key: "cd".repeat(32),
    name: "Untrusted",
    networkName: "Spoof",
    address: "127.0.0.1:7878",
    password: false,
  };
  const target = localNodeTarget(spoofed, "macos");
  expect(target.url).toBe("ws://127.0.0.1:7878/ws");
  expect(target.loopback).toBe(true);
  expect(target.secret).toBeUndefined();
  expect(JSON.parse(new TextDecoder().decode(target.data))).toEqual({ os: "macos" });

  // Password-protected local Node still demands explicit password entry.
  let askedPassword = false;
  try {
    localNodeTarget({ ...spoofed, password: true }, "macos");
  } catch (error) {
    askedPassword = error instanceof PasswordRequired;
  }
  expect(askedPassword).toBe(true);
  const withPassword = localNodeTarget({ ...spoofed, password: true }, "macos", "synthetic-pass");
  expect(JSON.parse(new TextDecoder().decode(withPassword.data))).toEqual({
    os: "macos",
    password: "synthetic-pass",
  });
});

test("manual refresh detects a late local Node and shares an unfinished probe", async () => {
  let probes = 0;
  const changes: Array<string | undefined> = [];
  const monitor = new LocalNodeMonitor({
    probe: (signal) =>
      probeLocalNode({
        signal,
        fetch: async () => {
          if (++probes === 1) throw new TypeError("connection refused");
          return new Response(VALID_BODY, { status: 200 });
        },
      }),
    onChange: (node) => changes.push(node?.name),
  });
  expect(await monitor.refresh()).toBeUndefined();
  const delayed = monitor.refresh();
  expect(monitor.refresh()).toBe(delayed);
  const found = await delayed;
  if (typeof found === "string") throw new Error("Unexpected inconclusive result");
  expect(found?.name).toBe("Studio Mac");
  expect(probes).toBe(2);
  expect(changes).toEqual(["Studio Mac"]);
  monitor.stop();
});

test("detects a local Node that starts later and awaits delayed initial probes", async () => {
  let running = false;
  const changes: Array<string | undefined> = [];
  const monitor = new LocalNodeMonitor({
    pollMs: 25,
    probe: async (signal) =>
      probeLocalNode({
        signal,
        fetch: async () => {
          if (!running) throw new TypeError("connection refused");
          return new Response(VALID_BODY, { status: 200 });
        },
      }),
    onChange: (node) => changes.push(node?.name),
  });
  try {
    monitor.start();
    await new Promise((resolve) => setTimeout(resolve, 40));
    expect(monitor.current).toBeUndefined();
    expect(changes).toEqual([]);

    running = true;
    await new Promise((resolve) => setTimeout(resolve, 80));
    expect(monitor.current?.name).toBe("Studio Mac");
    expect(changes).toEqual(["Studio Mac"]);
  } finally {
    monitor.stop();
  }

  // Delayed initial probe settles before waitForInitialProbe resolves.
  const delayed = new LocalNodeMonitor({
    pollMs: 5000,
    probe: async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
      return probeLocalNode({ fetch: async () => new Response(VALID_BODY, { status: 200 }) });
    },
    onChange: () => {},
  });
  try {
    delayed.start();
    expect(delayed.settled).toBe(false);
    const first = await delayed.waitForInitialProbe();
    expect(delayed.settled).toBe(true);
    if (typeof first === "string") throw new Error("Unexpected inconclusive result");
    expect(first?.name).toBe("Studio Mac");
  } finally {
    delayed.stop();
  }
});

test("keeps phone and existing own-network behavior unchanged and deduplicates nearby LAN", () => {
  const local = {
    network: "ab".repeat(32),
    key: "cd".repeat(32),
    name: "Studio Mac",
    networkName: "Home Network",
    address: "127.0.0.1:7878",
    password: false,
  };
  expect(onboardingMode({ hasHelper: false, hasOwnNetwork: false, localNode: local })).toEqual({
    kind: "pair-only",
  });
  expect(onboardingMode({ hasHelper: true, hasOwnNetwork: true, localNode: local })).toEqual({
    kind: "saved-network",
  });
  expect(
    shouldConfirmNewNetwork({ hasOwnNetwork: false, localNode: undefined, sawLocal: true }),
  ).toBe(true);
  expect(shouldConfirmNewNetwork({ hasOwnNetwork: true, localNode: local, sawLocal: true })).toBe(
    false,
  );
  expect(localNeedsPassword({ ...local, password: true }, true)).toBe(true);
  expect(localNeedsPassword({ ...local, password: false }, true)).toBe(false);
  expect(localNeedsPassword(undefined, true)).toBe(false);

  const deduped = dedupeNearbyWithLocal(
    [
      {
        network: "ab".repeat(32),
        key: "cd".repeat(32),
        name: "Studio Mac",
        networkName: "Home Network",
        address: "192.0.2.5:7878",
      },
      {
        network: "ef".repeat(32),
        key: "11".repeat(32),
        name: "Linux Box",
        networkName: "Lab",
        address: "192.0.2.9:7878",
      },
    ],
    local,
  );
  expect(deduped.map((n) => n.name)).toEqual(["Linux Box"]);
});

test("refuses starting or connecting an owned Network when a pending recovery identity or read failure exists", async () => {
  let held: { device: StoredDevice; records: Uint8Array[] } | undefined;
  let saveCalls = 0;
  let failSecondSave = true;
  let failLoad = false;
  const store: DeviceStore = {
    async load() {
      if (failLoad) throw new Error("Keychain locked");
      return held;
    },
    async save(device, records) {
      saveCalls++;
      if (failSecondSave && saveCalls === 2) {
        throw new Error("Simulated roster save failure");
      }
      held = { device, records };
    },
    async saveRecords(records) {
      if (held) held = { ...held, records };
    },
    async clear() {
      held = undefined;
    },
  };

  // Simulate pairIdentity pre-admission save succeeding, then post-admission roster save failing.
  const sealed = await generateIdentity();
  const pendingDevice: StoredDevice = {
    sealed,
    network: new Uint8Array(32).fill(0xab),
    node: new Uint8Array(32).fill(0xcd),
    url: "ws://127.0.0.1:7878/ws",
  };
  await store.save(pendingDevice, []);
  let secondFailed = false;
  try {
    await store.save(pendingDevice, [new Uint8Array([9, 9, 9])]);
  } catch {
    secondFailed = true;
  }
  expect(secondFailed).toBe(true);
  expect(held?.records).toEqual([]);

  const client = new NativeClient(store);
  try {
    // Creating a new Network must be refused before helper start.
    let blockedNew = false;
    try {
      await client.ensureClearForOwned(false);
    } catch (error) {
      blockedNew = String(error).includes("pairing identity is already saved");
    }
    expect(blockedNew).toBe(true);

    // Direct connectOwned for another Node must also refuse and preserve the pending identity.
    let blockedOwned = false;
    try {
      await client.connectOwned(SYNTHETIC_APP_KEY);
    } catch (error) {
      blockedOwned = String(error).includes("already saved for another Node");
    }
    expect(blockedOwned).toBe(true);
    expect(held?.device.sealed.publicKey).toEqual(sealed.publicKey);
    expect(held?.records).toEqual([]);

    // Store read failure must also abort creation rather than overwriting blindly.
    failLoad = true;
    let blockedRead = false;
    try {
      await client.ensureClearForOwned(false);
    } catch (error) {
      blockedRead = String(error).includes("Keychain locked");
    }
    expect(blockedRead).toBe(true);

    // Once storage recovers, the original pending identity is still intact for retry.
    failLoad = false;
    failSecondSave = false;
    const loaded = await store.load();
    expect(loaded?.device.sealed.publicKey).toEqual(sealed.publicKey);
    expect(loaded?.device.network).toEqual(pendingDevice.network);
    expect(loaded?.device.node).toEqual(pendingDevice.node);
    expect(loaded?.records).toEqual([]);
  } finally {
    await client.close();
  }
});

test("only explicit desktop startup can use a local device beside another saved Node", async () => {
  const { device, records } = parseAppKey(SYNTHETIC_APP_KEY);
  const original = { ...device, node: new Uint8Array(32).fill(11) };
  let writes = 0;
  const persistent = {
    load: async () => ({ device: original, records }),
    save: async () => {
      writes++;
    },
    saveRecords: async () => {},
    clear: async () => {},
  };
  const client = new NativeClient(persistent);
  const verify = KeptDevice.of;
  const stores: DeviceStore[] = [];
  try {
    KeptDevice.of = async (_device, _records, store) => {
      stores.push(store);
      return {
        get keypair(): never {
          throw new Error("Synthetic attach failure");
        },
      } as unknown as KeptDevice;
    };
    await expect(client.connectOwned(SYNTHETIC_APP_KEY, true)).rejects.toThrow("another Node");
    await expect(client.connectOwned(SYNTHETIC_APP_KEY, true, true)).rejects.toThrow(
      "Synthetic attach failure",
    );
    expect(stores.length).toBe(1);
    expect(await stores[0].load()).toEqual({ device, records });
    expect(writes).toBe(0);
    expect(client.store).toBe(persistent);
    expect((await client.store.load())?.device.node).toEqual(original.node);
  } finally {
    KeptDevice.of = verify;
    await client.close();
  }
});

test("a helper cannot replace a different device on the same Network and Node", async () => {
  const { device, records } = parseAppKey(SYNTHETIC_APP_KEY);
  const original = { ...device, sealed: await generateIdentity() };
  let saves = 0;
  const client = new NativeClient({
    load: async () => ({ device: original, records }),
    save: async () => {
      saves++;
      throw new Error("Unexpected identity write");
    },
    saveRecords: async () => {},
    clear: async () => {},
  });
  // Isolate the pre-write decision from roster validation. The synthetic
  // store refuses every write, so no connection can be opened.
  const verify = KeptDevice.of;
  KeptDevice.of = async () => ({}) as KeptDevice;
  let message = "";
  try {
    await client.ensureClearForOwned(true);
    await client.connectOwned(SYNTHETIC_APP_KEY).catch((cause) => {
      message = String(cause);
    });
    expect(saves).toBe(0);
    expect(message.includes("different device")).toBe(true);
    expect(client.snapshot.error).toBe(message);
    expect(client.snapshot.phase).toBe("unpaired");
  } finally {
    KeptDevice.of = verify;
    await client.close();
  }
});

test("forgetting interrupted pairing rechecks the identity and refuses a recovered roster", async () => {
  const { device, records } = parseAppKey(SYNTHETIC_APP_KEY);
  const other = { ...device, sealed: await generateIdentity() };
  let saved = { device, records: [] as Uint8Array[] };
  let locked = false;
  let clears = 0;
  const client = new NativeClient({
    async load() {
      if (locked) throw new Error("Identity unavailable");
      return saved;
    },
    async save() {},
    async saveRecords() {},
    async clear() {
      clears++;
      throw new Error("Could not remove identity");
    },
  });
  try {
    await client.restore();
    expect(client.snapshot.pendingPairing).toBe(true);
    saved = { device: other, records: [] };
    await client.forgetPendingPairing(client.snapshot.pairingVersion);
    expect(clears).toBe(0);
    await client.restore();
    saved = { device: other, records };
    await client.forgetPendingPairing(client.snapshot.pairingVersion);
    expect(clears).toBe(0);
    expect(client.snapshot.pendingPairing).toBe(false);
    saved = { device, records: [] };
    await client.restore();
    locked = true;
    await client.forgetPendingPairing(client.snapshot.pairingVersion);
    expect(clears).toBe(0);
    locked = false;
    await client.restore();
    await client.forgetPendingPairing(client.snapshot.pairingVersion);
    expect(clears).toBe(1);
    expect(client.snapshot.phase).toBe("unpaired");
    expect(client.snapshot.pendingPairing).toBe(true);
    expect(client.snapshot.error.includes("Could not remove identity")).toBe(true);
  } finally {
    await client.close();
  }
});

test("a cancelled pairing offers recovery after a busy identity write settles", async () => {
  let writing = false;
  let finish = () => {};
  let saved: StoredDevice | undefined;
  const client = new NativeClient({
    async load() {
      if (writing) throw new Error("Identity store is busy");
      return saved && { device: saved, records: [] };
    },
    async save(device) {
      writing = true;
      await new Promise<void>((resolve) => {
        finish = resolve;
      });
      saved = device;
      writing = false;
    },
    async saveRecords() {},
    async clear() {
      throw new Error("Unexpected clear");
    },
  });
  const fetch = globalThis.fetch;
  globalThis.fetch = async () => new Response(VALID_BODY);
  try {
    const pairing = client.pair("https://node.example.test");
    for (let i = 0; !writing && i < 100; i++)
      await new Promise((resolve) => setTimeout(resolve, 5));
    expect(writing).toBe(true);
    client.cancelPairing();
    await pairing;
    expect(client.snapshot.phase).toBe("unpaired");
    expect(client.snapshot.pendingPairing).toBe(false);
    finish();
    for (let i = 0; !client.snapshot.pendingPairing && i < 100; i++)
      await new Promise((resolve) => setTimeout(resolve, 5));
    expect(client.snapshot.pendingPairing).toBe(true);
  } finally {
    globalThis.fetch = fetch;
    client.cancelPairing();
    finish();
    await client.close();
  }
});

for (const timeout of [false, true]) {
  test(`forget during a native pairing write ${timeout ? "times out without clearing" : "clears only after the write"}`, async () => {
    let writing!: () => void;
    const started = new Promise<void>((resolve) => {
      writing = resolve;
    });
    let finish!: () => void;
    const gate = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const events: string[] = [];
    let saved: StoredDevice | undefined;
    const client = new NativeClient({
      async load() {
        return saved && { device: saved, records: [] };
      },
      async save(device) {
        writing();
        await gate;
        saved = device;
        events.push("save");
      },
      async saveRecords() {},
      async clear() {
        events.push("clear");
        saved = undefined;
      },
    });
    const fetch = globalThis.fetch;
    globalThis.fetch = async () => new Response(VALID_BODY);
    const clock = installFakeClock();
    try {
      const pairing = client.pair("https://node.example.test");
      await started;
      const forgetting = client.forget(client.snapshot.pairingVersion);
      await pairing;
      await clock.advance(0);
      expect(events).toEqual([]);
      if (timeout) {
        const refused = expect(forgetting).rejects.toThrow("not forgotten");
        await clock.advance(STORE_TIMEOUT_MS);
        await refused;
        // The version returns only after the native write and recovery read settle.
        expect(client.snapshot.pairingVersion).toBe(undefined);
        const settled = new Promise<void>((resolve) => {
          const stop = client.watch((next) => {
            if (next.pairingVersion === undefined) return;
            stop();
            resolve();
          });
        });
        finish();
        await settled;
        expect(events).toEqual(["save"]);
        expect(client.snapshot.pendingPairing).toBe(true);
        await client.forget();
      } else {
        finish();
        await forgetting;
      }
      expect(events).toEqual(["save", "clear"]);
      expect(client.snapshot.pendingPairing).toBe(false);
    } finally {
      clock.restore();
      globalThis.fetch = fetch;
      finish();
      await client.close();
    }
  });
}

test("an unfinished loopback response is inconclusive after the deadline", async () => {
  const reply = await probeLocalNode({
    timeoutMs: 60,
    fetch: async () => new Response(new ReadableStream<Uint8Array>()),
  });
  expect(reply).toBe("timeout");
});

test("a cancelled retry cannot forget or replace an identity until the write settles", async () => {
  let release = () => {};
  let writes = 0;
  let clears = 0;
  const device = {
    sealed: await generateIdentity(),
    network: new Uint8Array(32).fill(0xab),
    node: new Uint8Array(32).fill(0xcd),
    url: "https://node.example.test",
  };
  const saved = { device, records: [] as Uint8Array[] };
  const client = new NativeClient({
    async load() {
      return saved;
    },
    async save() {
      writes++;
      await new Promise<void>((resolve) => {
        release = resolve;
      });
      // A concurrent admission restored a roster before cancellation settled.
      saved.records = [new Uint8Array([1])];
    },
    async saveRecords() {},
    async clear() {
      clears++;
    },
  });
  const fetch = globalThis.fetch;
  globalThis.fetch = async () => new Response(VALID_BODY);
  try {
    await client.restore();
    const attempt = client.pair("https://node.example.test");
    for (let i = 0; !writes && i < 100; i++) await new Promise((resolve) => setTimeout(resolve, 5));
    expect(writes).toBe(1);
    client.cancelPairing();
    await attempt;
    expect(await client.forgetPendingPairing(client.snapshot.pairingVersion)).toBe(false);
    await expect(client.pair("https://node.example.test")).rejects.toThrow("still finishing");
    expect(writes).toBe(1);
    expect(clears).toBe(0);
    release();
    for (let i = 0; client.snapshot.pendingPairing && i < 100; i++)
      await new Promise((resolve) => setTimeout(resolve, 5));
    expect(client.snapshot.pendingPairing).toBe(false);
    expect(saved.records.length).toBe(1);
  } finally {
    globalThis.fetch = fetch;
    release();
    await client.close();
  }
});

test("a stale pending identity version cannot confirm a replacement pairing", async () => {
  const { device } = parseAppKey(SYNTHETIC_APP_KEY);
  let current = device;
  let clears = 0;
  const client = new NativeClient({
    async load() {
      return { device: current, records: [] };
    },
    async save() {},
    async saveRecords() {},
    async clear() {
      clears++;
    },
  });
  try {
    await client.restore();
    const version = client.snapshot.pairingVersion;
    current = { ...device, sealed: await generateIdentity() };
    await client.restore();
    expect(await client.forgetPendingPairing(version)).toBe(false);
    expect(clears).toBe(0);
    expect(await client.forgetPendingPairing(client.snapshot.pairingVersion)).toBe(true);
    expect(clears).toBe(1);
  } finally {
    await client.close();
  }
});
