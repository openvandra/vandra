// Remove these migration tests before the first public release.
import { generateSealedKeypair } from "@openvandra/keywire";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { afterEach, expect, it, vi } from "vitest";
import { loadDevice } from "./device.ts";
import { migrateLegacyDevice } from "./legacyDevice.ts";
import { storage } from "./storageFixture.ts";

afterEach(() => vi.unstubAllGlobals());

it("keeps an old paired identity and roster before removing its source", async () => {
  const db = storage(4);
  const keys = await generateSealedKeypair();
  const old = {
    sealed: keys.sealed,
    network: new Uint8Array(32),
    node: new Uint8Array(32).fill(1),
    credentials: [Uint8Array.of(1)],
  };
  db.stores.get("device")!.set("self", old);
  const records = [Uint8Array.of(2)];
  db.stores.get("roster")!.set(0, records[0]);
  db.stores.get("mirrors")!.set("node/sessions", { old: true });
  db.stores.get("outbox")!.set("id", { atMs: 123, payload: Uint8Array.of(3) });
  const target = memoryDeviceStore();
  vi.spyOn(target, "save").mockRejectedValueOnce(new Error("disk full"));
  await expect(migrateLegacyDevice(target, () => "wss://example.test/ws")).rejects.toThrow(
    "disk full",
  );
  expect(db.stores.get("device")!.has("self")).toBe(true);
  await migrateLegacyDevice(target, () => "wss://example.test/ws");
  expect(await target.load()).toEqual({
    device: {
      sealed: keys.sealed,
      network: old.network,
      node: old.node,
      url: "wss://example.test/ws",
    },
    records,
  });
  expect(db.stores.get("device")!.size).toBe(0);
  expect(db.stores.get("mirrors")!.size).toBe(0);
  expect(db.stores.get("outbox")!.get("id")).toMatchObject({
    sinceMs: 123,
    rejected: expect.any(String),
    payload: Uint8Array.of(3),
  });
});

it("opens a browser key kept in the previous format without pairing again", async () => {
  const db = storage(4);
  const keys = await generateSealedKeypair();
  db.stores.get("device")!.set("self", {
    sealed: keys.sealed,
    network: new Uint8Array(32),
    node: new Uint8Array(32).fill(1),
    credentials: [],
    url: "wss://example.test/ws",
  });
  const device = await loadDevice();
  expect(device?.keypair.publicKey).toEqual(keys.keypair.publicKey);
  expect(device?.url).toBe("wss://example.test/ws");
  expect((await loadDevice())?.keypair.publicKey).toEqual(keys.keypair.publicKey);
});

it("opens a database made without the old device stores", async () => {
  const db = storage(7);
  db.stores.delete("device");
  db.stores.delete("roster");
  db.stores.set("mirrorTimes", new Map());
  await expect(loadDevice()).resolves.toBeUndefined();
  expect(db.stores.has("device")).toBe(true);
});
