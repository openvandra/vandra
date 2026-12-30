import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { scanPairing } from "./scan-pairing.ts";

test("scanning preserves cancel and rejects oversized or unrelated QR content before pairing", async () => {
  expect(await scanPairing({ scan: async () => null })).toBeNull();
  await expect(scanPairing({ scan: async () => "x".repeat(16 * 1024 + 1) })).rejects.toThrow(
    "too long",
  );
  await expect(
    scanPairing({ scan: async () => "https://example.test/unrelated" }),
  ).rejects.toThrow();
  await expect(
    scanPairing({
      scan: async () => {
        throw new Error("Camera denied");
      },
    }),
  ).rejects.toThrow("Camera denied");
});

test("a scan pauses recovery across foreground events and yields to manual intent", async () => {
  const client = new NativeClient();
  let reads = 0;
  client.store.load = async () => {
    reads++;
    throw new Error("Locked");
  };
  try {
    await client.restore();
    const finish = client.pauseRestore();
    client.suspend();
    client.checkConnection(true);
    await new Promise((resolve) => setTimeout(resolve, 600));
    expect(reads).toBe(1);
    await expect(client.pair("vandra:invalid")).rejects.toThrow();
    expect(finish(true)).toBe(false);
    client.checkConnection(true);
    expect(reads).toBe(1);
    await client.restore();
    const next = client.pauseRestore();
    await client.close();
    expect(next(true)).toBe(false);
    expect(reads).toBe(2);
  } finally {
    await client.close();
  }
});
