import { afterEach, expect, it, vi } from "vitest";
import * as shell from "../shared/shell.ts";
import { loadAppDevice } from "./appDevice.ts";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function answer() {
  const kp = await crypto.subtle.generateKey({ name: "X25519" }, true, ["deriveBits"]);
  return {
    pkcs8: btoa(
      String.fromCharCode(...new Uint8Array(await crypto.subtle.exportKey("pkcs8", kp.privateKey))),
    ),
    public: Array.from(new Uint8Array(await crypto.subtle.exportKey("raw", kp.publicKey)), (b) =>
      b.toString(16).padStart(2, "0"),
    ).join(""),
    network: "01".repeat(32),
    node: "02".repeat(32),
    records: [] as string[],
  };
}

it("imports the app key without granting it admission absent roster records", async () => {
  vi.spyOn(shell, "deviceKey").mockResolvedValue(await answer());
  vi.stubGlobal("location", { protocol: "http:", host: "127.0.0.1:7878" });
  const open = vi.fn(() => {
    throw new Error("unexpected IndexedDB");
  });
  vi.stubGlobal("indexedDB", { open });
  const device = await loadAppDevice();
  expect(device?.standing()).toBe("expired");
  expect(device?.status()).toEqual({ standing: "expired", lapsing: false });
  expect(open).not.toHaveBeenCalled();
});

it("rejects malformed or oversized shell roster records", async () => {
  const key = await answer();
  vi.stubGlobal("location", { protocol: "http:", host: "127.0.0.1:7878" });
  const bridge = vi.spyOn(shell, "deviceKey");
  for (const records of [undefined, ["%%%"], ["AA=="], ["A".repeat(1372)], Array(2049).fill("")]) {
    bridge.mockResolvedValue({ ...key, records });
    await expect(loadAppDevice()).rejects.toThrow();
  }
});
