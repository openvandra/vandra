import { generateSealedKeypair } from "@openvandra/keywire";
import { afterEach, expect, it, vi } from "vitest";
import { deviceStore, loadDevice, nodeURL } from "./device.ts";
import { forgetDevice } from "./roster.ts";
import { storage } from "./storageFixture.ts";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it.each([
  ["https:", "wss"],
  ["http:", "ws"],
])("uses the page's scheme for %s", (protocol, scheme) => {
  vi.stubGlobal("location", { protocol, host: "node.example.test" });
  expect(nodeURL()).toBe(`${scheme}://node.example.test/ws`);
});

it("opens the sealed device through keywire and rejects malformed roster records", async () => {
  storage();
  const keys = await generateSealedKeypair();
  const kept = {
    sealed: keys.sealed,
    network: new Uint8Array(32),
    node: new Uint8Array(32).fill(1),
    url: "wss://node.example.test/ws",
  };
  await deviceStore.save(kept, []);
  const device = await loadDevice();
  expect(device?.keypair.publicKey).toEqual(keys.keypair.publicKey);
  expect(device?.standing()).toBe("expired");
  await deviceStore.save(kept, [Uint8Array.of(1)]);
  await expect(loadDevice()).rejects.toThrow();
});

it("does not clear caches if forgetting the identity fails", async () => {
  const db = storage();
  const clear = vi.spyOn(deviceStore, "clear").mockRejectedValue(new Error("storage unavailable"));
  await expect(forgetDevice()).rejects.toThrow("storage unavailable");
  expect(clear).toHaveBeenCalledOnce();
  expect(db.open).not.toHaveBeenCalled();
});

it("clears cached application state after forgetting the identity", async () => {
  const db = storage();
  vi.spyOn(deviceStore, "clear").mockResolvedValue();
  await forgetDevice();
  expect([...db.stores.keys()]).toEqual([
    "device",
    "roster",
    "anonymous",
    "outbox",
    "mirrors",
    "mirrorTimes",
    "logs",
    "logTimes",
  ]);
});
