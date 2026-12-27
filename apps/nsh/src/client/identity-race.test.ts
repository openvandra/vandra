import { create } from "@bufbuild/protobuf";
import { KeptDevice } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { SharedSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { fileIdentityStore } from "../identity.ts";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { parseAppKey } from "./app-key.ts";
import { installFakeClock } from "./blackhole-remote.ts";
import { NativeClient } from "./client.ts";
import { Drafts } from "./drafts.ts";
import { identityDeviceStore } from "./identity-store.ts";
import { generateIdentity } from "./pair.ts";
import { STORE_TIMEOUT_MS } from "./timeout.ts";

const prefix = [48, 46, 2, 1, 0, 48, 5, 6, 3, 43, 101, 110, 4, 34, 4, 32];
const appKey = JSON.stringify({
  pkcs8: btoa(String.fromCharCode(...prefix, ...new Uint8Array(32).fill(7))),
  public: "08".repeat(32),
  network: "09".repeat(32),
  node: "0a".repeat(32),
  url: "http://127.0.0.1:17979/",
  records: ["AQID"],
});

function sharedFiles() {
  const suffix = crypto.getRandomValues(new Uint32Array(4)).join("-");
  const open = () => fileIdentityStore("test-race", `identity-${suffix}`);
  return {
    first: identityDeviceStore(open()),
    second: identityDeviceStore(open()),
    raw: () => open().load(),
    cleanup: () => open().delete(),
  };
}

for (const [source, replace, writing] of [
  ["pairing", false, false],
  ["pairing", true, false],
  ["pairing", true, true],
  ["pairing", false, true],
  ["owned connection", true, false],
] as const) {
  test(`forget during the first ${source} ${writing ? "write" : "read"} ${replace ? "preserves a replacement device and its draft" : "clears the confirmed device and its draft"}`, async () => {
    const { first, second, raw, cleanup } = sharedFiles();
    const { device } = parseAppKey(appKey);
    let stored = "";
    const drafts = new Drafts({
      read: async () => null,
      write: async (value) => {
        stored = value;
      },
    });
    let blocked!: () => void;
    const started = new Promise<void>((resolve) => {
      blocked = resolve;
    });
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    let block = false;
    const client = new NativeClient(
      {
        ...first,
        async load() {
          if (block && !writing) {
            blocked();
            await gate;
          }
          return first.load();
        },
        async save(next, records) {
          if (writing) {
            blocked();
            await gate;
          }
          await first.save(next, records);
        },
      },
      drafts,
    );
    const fetch = globalThis.fetch;
    globalThis.fetch = async () =>
      new Response(
        JSON.stringify({
          vandra: "node",
          node: {
            network: "09".repeat(32),
            key: "0a".repeat(32),
            name: "Synthetic",
            networkName: "Test",
            password: false,
          },
        }),
      );
    try {
      await first.save(device, []);
      await client.restore();
      expect(client.snapshot.pendingPairing).toBe(true);
      const version = client.snapshot.pairingVersion;
      const replaceDevice = async () => {
        await second.load();
        await second.save(
          { ...device, url: "wss://node.example.test/ws", sealed: await generateIdentity() },
          [],
        );
      };
      if (writing && replace) await replaceDevice();
      block = true;
      const pairing =
        source === "pairing"
          ? client.pair("https://node.example.test")
          : expect(client.connectOwned(appKey)).rejects.toThrow("cancelled");
      await started;
      const forgetting = client.forget(version);
      if (!writing && replace) await replaceDevice();
      const before = await raw();
      expect(!!before).toBe(true);
      drafts.keep("message", [{ text: "Unsent" }], new Map());
      await drafts.flush();
      const savedDraft = stored;
      expect(savedDraft).toContain("Unsent");
      release();
      await pairing;
      if (replace) {
        await expect(forgetting).rejects.toThrow("not forgotten");
        expect(client.snapshot.error).toContain("not forgotten");
        expect((await raw()) === before).toBe(true);
        expect(drafts.take("message")?.value).toEqual([{ text: "Unsent" }]);
        expect(stored).toBe(savedDraft);
      } else {
        await forgetting;
        expect(await raw()).toBe(null);
        expect(drafts.take("message")).toBe(undefined);
      }
    } finally {
      release();
      globalThis.fetch = fetch;
      await client.close();
      await cleanup();
    }
  });
}

for (const timeout of [false, true]) {
  test(`forget during an owned identity write ${timeout ? "times out without reconnecting" : "clears only after the write"}`, async () => {
    let writing!: () => void;
    const started = new Promise<void>((resolve) => {
      writing = resolve;
    });
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    const events: string[] = [];
    const client = new NativeClient({
      async load() {
        return undefined;
      },
      async save() {
        writing();
        await gate;
        events.push("save");
      },
      async saveRecords() {},
      async clear() {
        events.push("clear");
      },
    });
    const verify = KeptDevice.of;
    const open = State.open;
    const clock = installFakeClock();
    KeptDevice.of = async () => ({}) as KeptDevice;
    State.open = async () => {
      events.push("connect");
      throw new Error("Unexpected connection");
    };
    try {
      const connecting = expect(client.connectOwned(appKey)).rejects.toThrow("cancelled");
      await started;
      const forgetting = client.forget();
      await clock.advance(0);
      expect(client.snapshot.phase).toBe("unpaired");
      if (timeout) {
        const refused = expect(forgetting).rejects.toThrow("not forgotten");
        await clock.advance(STORE_TIMEOUT_MS);
        await refused;
      }
      expect(events).toEqual([]);
      release();
      await connecting;
      if (timeout) {
        await clock.advance(0);
        expect(client.snapshot.error).toContain("not forgotten");
        expect(events).toEqual(["save"]);
        await client.forget();
      } else {
        await forgetting;
      }
      expect(events).toEqual(["save", "clear"]);
      expect(client.snapshot.phase).toBe("unpaired");
    } finally {
      release();
      clock.restore();
      KeptDevice.of = verify;
      State.open = open;
      await client.close();
    }
  });
}

test("forget refuses a roster admitted after the last empty-roster check", async () => {
  const { first, second, cleanup } = sharedFiles();
  const { device, records } = parseAppKey(appKey);
  const client = new NativeClient({
    ...first,
    async clear() {
      await second.saveRecords(records);
      await first.clear();
    },
  });
  try {
    await first.save(device, []);
    await client.restore();
    expect(client.snapshot.pendingPairing).toBe(true);
    const forgotten = await client.forgetPendingPairing(client.snapshot.pairingVersion);
    expect((await second.load())?.records).toEqual(records);
    expect(forgotten).toBe(false);
    expect(client.snapshot.error.length > 0).toBe(true);
  } finally {
    await client.close();
    await cleanup();
  }
});

test("a late helper save cannot overwrite another instance's new identity", async () => {
  const { first, second, cleanup } = sharedFiles();
  const { device } = parseAppKey(appKey);
  const other = { ...device, sealed: await generateIdentity() };
  const client = new NativeClient({
    ...first,
    async save(next, records) {
      await first.save(next, records);
      throw new Error("Unexpected overwrite");
    },
  });
  const verify = KeptDevice.of;
  KeptDevice.of = async () => {
    await second.save(other, []);
    return {} as KeptDevice;
  };
  try {
    await client.connectOwned(appKey).catch(() => {});
    const saved = await second.load();
    expect(saved?.device.sealed.publicKey).toEqual(other.sealed.publicKey);
    expect(saved?.records).toEqual([]);
    expect(client.snapshot.phase).toBe("unpaired");
  } finally {
    KeptDevice.of = verify;
    await client.close();
    await cleanup();
  }
});

for (const operation of ["forget", "saveRecords"]) {
  test(`opening a share cannot retarget the original device's ${operation}`, async () => {
    const suffix = crypto.getRandomValues(new Uint32Array(4)).join("-");
    const open = () => fileIdentityStore("test-share", `identity-${suffix}`);
    const primary = identityDeviceStore(open());
    const replacement = identityDeviceStore(open());
    const client = new NativeClient(primary);
    const { device, records } = parseAppKey(appKey);
    const openState = State.open;
    const openDevice = KeptDevice.open;
    try {
      await primary.save(device, records);
      const network = new SyntheticNetwork([{ sessions: 1, projects: 1, running: 0 }]);
      network.install(State, KeptDevice);
      await client.restore();
      expect(client.snapshot.phase).toBe("paired");
      KeptDevice.open = openDevice;
      await replacement.load();
      await replacement.clear();
      await replacement.save({ ...device, sealed: await generateIdentity() }, []);
      const before = await open().load();
      const share = create(SharedSchema, { id: new Uint8Array(32) });
      const guest = await client.guest(share).catch(() => undefined);
      const late = operation === "forget" ? client.forget() : primary.saveRecords(records);
      const refused = await late.then(
        () => false,
        () => true,
      );
      expect((await open().load()) === before).toBe(true);
      expect(refused).toBe(true);
      expect(guest !== undefined).toBe(true);
    } finally {
      KeptDevice.open = openDevice;
      State.open = openState;
      await client.close();
      await open().delete();
    }
  });
}
